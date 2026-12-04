#!/usr/bin/env python3
"""Generate the small JPEG fixtures used by the behavior-pinning tests.

The fixtures cover entropy modes, sampling layouts, restart intervals and color
spaces that the random100 corpus (baseline 4:4:4/4:2:0 only) does not exercise.
They are generated once and committed; tests never need this script. Re-run it
only to extend the corpus, then regenerate the golden file:

    scripts/gen_behavior_fixtures.py --cjpeg /path/to/ijg/cjpeg [--jpegtran /path/to/ijg/jpegtran]
    go test ./tests -run TestBehaviorGolden -update-golden

Requires Pillow and an IJG libjpeg 9 `cjpeg` binary. With --jpegtran the
arithmetic-coded files that actually contain restart markers are produced by
losslessly transcoding base_420 (cjpeg -arithmetic -restart N emits none for
some intervals): arith_420_restart_rows and arith_prog_420_restart4.
"""
import argparse
import os
import random
import subprocess
import sys
import tempfile

from PIL import Image, ImageDraw


def make_rgb(w, h, seed):
    rnd = random.Random(seed)
    img = Image.new("RGB", (w, h))
    px = img.load()
    for y in range(h):
        for x in range(w):
            px[x, y] = (
                (x * 255 // max(1, w - 1) + rnd.randint(-12, 12)) % 256,
                (y * 255 // max(1, h - 1) + rnd.randint(-12, 12)) % 256,
                ((x + y) * 255 // max(1, w + h - 2) + rnd.randint(-12, 12)) % 256,
            )
    if w >= 16 and h >= 16:
        d = ImageDraw.Draw(img)
        d.rectangle([w // 5, h // 5, w // 2, h // 2], outline=(255, 255, 255), width=2)
        d.ellipse([w // 2, h // 3, w - 4, h - 4], fill=(200, 30, 60))
        d.line([0, 0, w, h], fill=(0, 0, 0), width=1)
    return img


# name -> (source kind, cjpeg args)
VARIANTS = {
    "base_444": ("rgb", ["-sample", "1x1"]),
    "base_422": ("rgb", ["-sample", "2x1"]),
    "base_440": ("rgb", ["-sample", "1x2"]),
    "base_420": ("rgb", ["-sample", "2x2"]),
    "base_411": ("rgb", ["-sample", "4x1"]),
    "base_420_q10": ("rgb", ["-sample", "2x2", "-quality", "10"]),
    "base_444_q98": ("rgb", ["-sample", "1x1", "-quality", "98"]),
    "opt_420": ("rgb", ["-sample", "2x2", "-optimize"]),
    "restart_420_r3": ("rgb", ["-sample", "2x2", "-restart", "3"]),
    "restart_444_r1b": ("rgb", ["-sample", "1x1", "-restart", "1B"]),
    "restart_gray_r2": ("gray", ["-restart", "2"]),
    "prog_444": ("rgb", ["-sample", "1x1", "-progressive"]),
    "prog_420": ("rgb", ["-sample", "2x2", "-progressive"]),
    "prog_422": ("rgb", ["-sample", "2x1", "-progressive"]),
    "prog_gray": ("gray", ["-progressive"]),
    "prog_420_restart": ("rgb", ["-sample", "2x2", "-progressive", "-restart", "4"]),
    "arith_444": ("rgb", ["-sample", "1x1", "-arithmetic"]),
    "arith_420": ("rgb", ["-sample", "2x2", "-arithmetic"]),
    "arith_gray": ("gray", ["-arithmetic"]),
    "arith_prog_420": ("rgb", ["-sample", "2x2", "-arithmetic", "-progressive"]),
    "arith_420_restart": ("rgb", ["-sample", "2x2", "-arithmetic", "-restart", "5"]),
    "gray": ("gray", []),
    "gray_q20": ("gray", ["-quality", "20"]),
    "rgb_components": ("rgb", ["-rgb"]),
    "rgb_no_transform": ("rgb", ["-rgb1"]),
    "bgycc_420": ("rgb", ["-bgycc", "-sample", "2x2"]),
    "tiny_1x1": ("rgb1", []),
    "tiny_9x7_420": ("rgb9", ["-sample", "2x2"]),
}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--cjpeg", required=True)
    ap.add_argument("--jpegtran")
    ap.add_argument("--out", default=os.path.join(os.path.dirname(__file__), "..", "tests", "testdata", "behavior"))
    args = ap.parse_args()
    os.makedirs(args.out, exist_ok=True)

    sizes = {"rgb": (61, 47), "gray": (53, 38), "rgb1": (1, 1), "rgb9": (9, 7)}
    with tempfile.TemporaryDirectory() as tmp:
        for name, (kind, extra) in VARIANTS.items():
            w, h = sizes[kind]
            img = make_rgb(w, h, seed={"rgb": 1, "gray": 2, "rgb1": 3, "rgb9": 4}[kind])
            src = os.path.join(tmp, name + (".pgm" if kind == "gray" else ".ppm"))
            (img.convert("L") if kind == "gray" else img).save(src)
            dst = os.path.join(args.out, name + ".jpg")
            cmd = [args.cjpeg] + extra + ["-outfile", dst, src]
            subprocess.run(cmd, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)

        # 4-component files written by Pillow (Adobe APP14, transform 0, inverted CMYK).
        cmyk = make_rgb(37, 29, seed=5).convert("CMYK")
        cmyk.save(os.path.join(args.out, "cmyk_pillow.jpg"), quality=90, subsampling=0)
        cmyk.save(os.path.join(args.out, "cmyk_pillow_prog.jpg"), quality=75, progressive=True)

    if args.jpegtran:
        base = os.path.join(args.out, "base_420.jpg")
        for name, extra in (("arith_420_restart_rows", ["-arithmetic", "-restart", "1B"]),
                            ("arith_prog_420_restart4", ["-arithmetic", "-progressive", "-restart", "4"])):
            subprocess.run([args.jpegtran] + extra + ["-copy", "none", "-outfile", os.path.join(args.out, name + ".jpg"), base],
                           check=True, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)

    print("generated", len(os.listdir(args.out)), "files in", args.out)


if __name__ == "__main__":
    sys.exit(main())
