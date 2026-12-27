#!/usr/bin/env python3
import os
import tempfile
import urllib.request

OUT_DIR = "tests/testdata/random100"
TIMEOUT_SECONDS = 30
MAX_IMAGE_BYTES = 16 * 1024 * 1024
URL = "https://picsum.photos/800/600.jpg"

os.makedirs(OUT_DIR, exist_ok=True)


def download_one(url: str, dest: str) -> None:
    with urllib.request.urlopen(url, timeout=TIMEOUT_SECONDS) as resp:
        data = resp.read(MAX_IMAGE_BYTES + 1)
    if len(data) > MAX_IMAGE_BYTES:
        raise ValueError(f"response exceeds {MAX_IMAGE_BYTES} byte cap")
    if len(data) < 4 or data[:2] != b"\xff\xd8":
        raise ValueError("downloaded payload does not start with JPEG SOI")
    fd, tmp_path = tempfile.mkstemp(prefix=".dl-", dir=os.path.dirname(dest))
    try:
        with os.fdopen(fd, "wb") as f:
            f.write(data)
        os.replace(tmp_path, dest)
    except Exception:
        try:
            os.unlink(tmp_path)
        except OSError:
            pass
        raise


print(f"Downloading 100 images to {OUT_DIR}...")
for i in range(1, 101):
    filename = os.path.join(OUT_DIR, f"img_{i:03d}.jpg")
    try:
        download_one(URL, filename)
        if i % 10 == 0:
            print(f"Downloaded {i}/100 images")
    except Exception as e:
        print(f"Failed to download image {i}: {e}")

print("Download complete.")
