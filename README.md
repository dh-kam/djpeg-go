# djpeg-go

[English](README.md) | [한국어](README.ko.md)

`djpeg-go` is a Pure Go port of the JPEG decompressor path from the
Independent JPEG Group's JPEG software. The library goal is a libjpeg-compatible
decompressor API; the `cmd/djpeg` binary is a CLI compatibility and debug tool
built on top of that API. The current reference upstream is IJG libjpeg 9f,
released on 14-Jan-2024.

The decoder is implemented in Go with zero CGo dependencies and does not link
to libjpeg at runtime. The local `jpeg-9f/` tree is kept as an upstream
reference for parity and historical comparison.

## Status

- **Full JPEG coding-process coverage (32/32 behavior fixtures)**: baseline,
  extended sequential, and progressive modes with both Huffman and arithmetic
  entropy coding, restart intervals, all common subsampling layouts (4:4:4,
  4:2:2, 4:4:0, 4:2:0, 4:1:1), grayscale, RGB, CMYK/YCCK, big-gamut YCC/RGB
  (`LSE` / subtract-green), plus scanline, raw-component, and DCT-coefficient
  outputs.
- **Exact rendering parity**:
  - `CompatibilityLibjpegTurbo` (alias: `CompatibilityPopplerPDF`) is
    **pixel-exact (100.00%, 0 diff pixels)** with `libjpeg-turbo 2.1.5`
    (Poppler / ImageMagick 7 / Pillow) across the `random100` corpus, the
    GeoTopo PDF fixture, the IJG reference rose photo, and the behavior fixture
    corpus (excluding big-gamut YCC, which `libjpeg-turbo` does not implement);
    see [docs/known-issues.md](docs/known-issues.md).
  - Default mode achieves **Exact-100 parity** against IJG 9f `djpeg -dct int`
    on `tests/testdata/random100` in both default smooth and `--nosmooth` modes.
- **Hardened for untrusted inputs**:
  - Unified `MaxMemoryBytes` accounting across retained markers, scan segments,
    iMCU streaming ring buffers, renderer scratch buffers, coefficient arrays,
    quantizers, `codec` input buffering, and CLI output writers.
  - Cooperative `context.Context` cancellation throughout marker parsing,
    entropy decoding, restart resync, reconstruction, rendering, and `codec`
    conversions.
  - Atomic DHT/DQT table staging, `insufficient_data` marker-hit latching
    (preventing Huffman CPU amplification), bounded `0xFF` padding reads, and
    umask/symlink-safe atomic CLI file staging.
- **CLI outputs**: PPM/PGM is the most thoroughly verified CLI output path;
  BMP, OS/2 BMP, Targa, RLE, and GIF/GIF0 writers are also included.

API tiers, versioning and compatibility promises: [docs/stability.md](docs/stability.md).

## Performance & Library Comparison

Measured **2026-12-27** on Linux x86-64, Intel Core i7-12700K (20 logical CPUs),
Go 1.25.7, single-threaded per-image decoding (Go: median of 3 × `benchtime=5x`
via `go test -bench -benchmem`; Pillow: median of 15–25 in-memory batch runs;
CLI: median of 5 full-corpus runs after warmup). Full methodology and history
are in [docs/performance.md](docs/performance.md).

### 1. High-Entropy Corpus (`tests/testdata/random100/*.jpg`)

100 baseline JPEGs, 20.02 MB compressed input, **21,262,941** output pixels.

| Library / Mode | Runtime | Output | Median Time | Throughput | vs `djpeg-go` Default | Heap Alloc / op | Allocs / op |
|---|---|---|---:|---:|---:|---:|---:|
| Pillow 12.1.1 (`libjpeg-turbo 2.1.5`) | Native C + SIMD | RGB24 | 162.1 ms | 131.2 MP/s | 1.91× faster | — (C heap) | — |
| `djpeg-go` (`DecodeRaster` + `WithFast`) | Pure Go | RGB24 | 285.9 ms | 74.4 MP/s | 1.08× faster | 70.2 MB | 6,724 |
| `djpeg-go` (`DecodeRaster` + `WithNoSmooth`) | Pure Go | RGB24 | 294.4 ms | 72.2 MP/s | 1.05× faster | 71.5 MB | 6,330 |
| **`djpeg-go` (`DecodeRaster`, Default IJG 9f)** | **Pure Go** | **RGB24** | **309.7 ms** | **68.7 MP/s** | **1.00×** | **71.0 MB** | **6,325** |
| `djpeg-go` (Streaming `ReadScanlines`, Default) | Pure Go | RGB24 row | 311.5 ms | 68.3 MP/s | 0.99× | **6.90 MB** | **6,108** |
| `djpeg-go` (`DecodeRaster`, `CompatibilityLibjpegTurbo`) | Pure Go | RGB24 | 318.2 ms | 66.8 MP/s | 0.97× | 72.7 MB | 6,483 |
| `gen2brain/jpegli` v0.4.2 | Go + WASM (`wazero`) | `*image.YCbCr` | 420.8 ms | 50.5 MP/s | 1.36× slower | 331.9 MB | 50,497 |
| Go stdlib `image/jpeg` (`jpeg.Decode` raw) | Pure Go | `*image.YCbCr` | 484.0 ms | 43.9 MP/s | 1.56× slower | 42.5 MB | 540 |
| Go stdlib `image/jpeg` → RGB24 (`codec.BackendStdlib`) | Pure Go | RGB24 | 604.0 ms | 35.2 MP/s | 1.95× slower | 151.9 MB | 3,522 |

> On `random100`, pure-Go `djpeg-go` is **1.56× faster** than raw `image/jpeg`
> (even without RGB conversion), **1.95× faster** when both output RGB24 (with
> **2.1× less heap** in one-shot mode and **22× less heap** in streaming
> scanline mode), **1.36× faster** than `gen2brain/jpegli` (WASM) with **4.7×
> less heap**, and within **1.91×** of native SIMD `libjpeg-turbo`.

### 2. Photographic & PDF Diagram Corpus (GeoTopo + IJG Rose, ×50)

100 decodes (GeoTopo 359×372 PDF diagram + IJG Rose 227×149 photo, ×50),
**8,368,550** output pixels at typical real-world compression ratios.

| Library / Mode | Runtime | Output | Median Time | Throughput | Heap Alloc / op | Allocs / op |
|---|---|---|---:|---:|---:|---:|
| Pillow 12.1.1 (`libjpeg-turbo 2.1.5`) | Native C + SIMD | RGB24 | 22.3 ms | 376.1 MP/s | — (C heap) | — |
| `djpeg-go` (`DecodeRaster` + `WithFast`) | Pure Go | RGB24 | 51.1 ms | 163.6 MP/s | 29.6 MB | 6,729 |
| `djpeg-go` (`DecodeRaster` + `WithNoSmooth`) | Pure Go | RGB24 | 51.5 ms | 162.6 MP/s | 29.5 MB | 6,331 |
| Go stdlib `image/jpeg` (`jpeg.Decode` raw) | Pure Go | `*image.YCbCr` | 61.8 ms | 135.5 MP/s | 15.3 MB | 600 |
| **`djpeg-go` (`DecodeRaster`, Default IJG 9f)** | **Pure Go** | **RGB24** | **63.8 ms** | **131.3 MP/s** | **30.3 MB** | **6,327** |
| `djpeg-go` (`DecodeRaster`, `CompatibilityLibjpegTurbo`) | Pure Go | RGB24 | 70.3 ms | 119.0 MP/s | 31.8 MB | 6,528 |
| `gen2brain/jpegli` v0.4.2 | Go + WASM (`wazero`) | `*image.YCbCr` | 102.1 ms | 82.0 MP/s | 135.3 MB | 49,970 |
| Go stdlib `image/jpeg` → RGB24 (`codec.BackendStdlib`) | Pure Go | RGB24 | 115.4 ms | 72.5 MP/s | 43.3 MB | 2,901 |

### 3. CLI Throughput & Feature Coverage

- **CLI batch (`random100`, 100 process invocations → PPM)**: `djpeg-go`
  decodes in **551.0 ms** (`--nosmooth`), **576.3 ms** (`--compatibility
  libjpeg-turbo`), and **577.2 ms** (default) vs **735.2 ms** for ImageMagick
  7.1.2-18 (`magick <in> ppm:-`) — **1.27× faster** per-file CLI turnaround
  thanks to lower process startup overhead.
- **Format & coding-process support (`tests/testdata/behavior/*.jpg`, 32 fixtures)**:

| Library | Decoded | Arithmetic (7) | Progressive + DRI | `libjpeg-turbo` Exact 4:2:0 | IJG 9 LSE / BG-YCC | Zero CGo |
|---|---:|:---:|:---:|:---:|:---:|:---:|
| **`djpeg-go`** | **32 / 32** | Yes | Yes | **Yes** (`CompatibilityLibjpegTurbo`) | **Yes** | **Yes** |
| Pillow 12.1.1 / ImageMagick 7.1.2 (`libjpeg-turbo 2.1.5`) | 31 / 32 | Yes | Yes | Reference | No (`0xF8` LSE fails) | No (C) |
| `gen2brain/jpegli` v0.4.2 | 24 / 32 | No (WASM trap) | No | No (`*image.YCbCr`) | No (skipped) | Yes (WASM) |
| Go stdlib `image/jpeg` (Go 1.25.7) | 23 / 32 | No | No | No (`*image.YCbCr`) | No | Yes |

## Output & Pixel Diff Comparison

Visual comparison against the **`libjpeg-turbo 2.1.5`** reference (byte-identical
to Poppler `pdfimages`, Pillow 12.1.1, and ImageMagick 7.1.2-18). The bottom row
shows the **×10 amplified per-pixel maximum channel error**
`max(|ΔR|, |ΔG|, |ΔB|) × 10`, where pure black (`Δ = 0`) marks a bit-exact RGB
match.

### GeoTopo PDF Diagram (`359×372`, 4:2:0 Baseline)

![Output and pixel diff comparison on GeoTopo PDF diagram](docs/images/diff-geotopo-p76.png)

### IJG Reference Rose Photo (`227×149`, 4:2:0 Baseline)

![Output and pixel diff comparison on IJG reference rose photo](docs/images/diff-ijg-rose.png)

| Decoder | GeoTopo Exact Pixels | GeoTopo `max \|Δ\|` / MAE / PSNR | Rose Exact Pixels | Rose `max \|Δ\|` / MAE / PSNR |
|---|---:|---:|---:|---:|
| **`djpeg-go` (`CompatibilityLibjpegTurbo`)** | **133,548 / 133,548 (100.00%)** | **0 / 0.0000 / ∞** | **33,823 / 33,823 (100.00%)** | **0 / 0.0000 / ∞** |
| `djpeg-go` (Default / IJG 9f scaled chroma IDCT) | 83,613 / 133,548 (62.61%) | 108 / 1.0066 / 37.40 dB | 14,939 / 33,823 (44.17%) | 28 / 0.7442 / 43.91 dB |
| `djpeg-go` (`--nosmooth`, box upsampling) | 81,453 / 133,548 (60.99%) | 114 / 1.3412 / 35.23 dB | 10,944 / 33,823 (32.36%) | 34 / 1.2762 / 39.88 dB |
| Go stdlib `image/jpeg` (Go 1.25.7) | 65,873 / 133,548 (49.33%) | 113 / 1.3971 / 35.23 dB | 6,073 / 33,823 (17.96%) | 34 / 1.3635 / 39.81 dB |
| `gen2brain/jpegli` v0.4.2 (WASM → `*image.YCbCr`) | 15,013 / 133,548 (11.24%) | 118 / 2.0355 / 34.48 dB | 5,353 / 33,823 (15.83%) | 34 / 1.4988 / 39.34 dB |

> Why they differ: `CompatibilityLibjpegTurbo` reproduces `libjpeg-turbo`'s 8×8
> integer IDCT, triangle fancy 4:2:0/4:2:2/4:4:0 chroma filter, and fixed-point
> YCbCr→RGB tables bit-for-bit. Default `djpeg-go` follows IJG 9f's 16×16
> scaled chroma IDCT (exact-100 against IJG 9f `djpeg`). Both Go `image/jpeg`
> and `gen2brain/jpegli` return `*image.YCbCr` (`SubsampleRatio420`), so RGB
> rendering falls back to nearest-neighbor chroma upsampling and Go's
> `color.YCbCrToRGB`.

## Upstream

This project is based in part on the work of the Independent JPEG Group. The
Go implementation follows IJG data structures, marker parsing, entropy decode,
IDCT behavior, color conversion, and selected `djpeg` output semantics where
they are relevant to the port.

Important upstream references:

- `jpeg-9f/README`: upstream IJG license and documentation
- `jpeg-9f/jd*.c`, `jpeg-9f/jidct*.c`, `jpeg-9f/jdsample.c`,
  `jpeg-9f/jdcolor.c`: decoder behavior used as the reference
- `jpeg-9f/.libs/djpeg`: not shipped. The bundled `jpeg-9f/` tree is a trimmed
  copy (some files removed, debug prints, no build output) and does not build
  as-is; `scripts/exact100_compare.py` / `scripts/perf_compare.py` need a
  pristine IJG 9f `djpeg` build or an installed `djpeg`.

This project is not affiliated with the Independent JPEG Group.

## Build

```bash
make build
```

To install the CLI into your `GOBIN`:

```bash
go install ./cmd/djpeg
```

Build one release target:

```bash
make linux-amd64-release VERSION=v0.11.1-202612.1-9f
```

Build all release targets:

```bash
make release VERSION=v0.11.1-202612.1-9f
```

Release tags use `vSEMVER-YYYYMM.seq-upstreamversion`, for example
`v0.11.1-202612.1-9f`. To print the next tag for the current month:

```bash
make bump-up SEMVER=0.11.1 UPSTREAM_VERSION=9f
```

## Quick Use

Use the decoder as a Go library:

```go
package main

import (
	"image/png"
	"os"

	libjpeg "github.com/dh-kam/djpeg-go"
)

func main() {
	in, err := os.Open("input.jpg")
	if err != nil {
		panic(err)
	}
	defer in.Close()

	img, err := libjpeg.Decode(in)
	if err != nil {
		panic(err)
	}

	out, err := os.Create("output.png")
	if err != nil {
		panic(err)
	}
	defer out.Close()

	if err := png.Encode(out, img); err != nil {
		panic(err)
	}
}
```

Use raw pixels when exact byte layout, cancellation, or memory caps matter:

```go
raster, err := libjpeg.DecodeRaster(
	input,
	libjpeg.WithContext(ctx),
	libjpeg.WithMaxMemory(64<<20),
	libjpeg.WithCompatibility(libjpeg.CompatibilityPopplerPDF),
)
if err != nil {
	return err
}
// raster.Pix is top-down Gray8, RGB24, or CMYK32 data with raster.Stride bytes per row.
```

The import path reflects the repository name. The examples alias the root
package as `libjpeg` because the public API is designed as a libjpeg/Poppler
integration surface; `djpeg` parity remains a regression test and CLI frontend.

Decode a JPEG to raw binary PPM/PGM:

```bash
./dist/djpeg-linux-amd64-debug --ppm input.jpg > output.ppm
```

Disable fancy upsampling:

```bash
./dist/djpeg-linux-amd64-debug --dct int --nosmooth --ppm input.jpg > output.ppm
```

Match Poppler/ImageMagick-style output for PDF 4:2:0 DCT streams:

```bash
./dist/djpeg-linux-amd64-debug --compatibility libjpeg-turbo --ppm input.jpg > output.ppm
```

The older `--turbo-fancy` flag remains as a deprecated alias for that
compatibility profile.

Write to a file (atomic temp-file staging respecting `umask` and preserving
existing file permissions):

```bash
./dist/djpeg-linux-amd64-debug --ppm --outfile output.ppm input.jpg
```

More examples are in [docs/examples.md](docs/examples.md). The public Go
library facade is documented in [docs/library-api.md](docs/library-api.md).

## Backend Factory (`codec`) — recommended SDK entry point

The `codec` subpackage puts the pure-Go decoder and Go's `image/jpeg` behind
one `codec.Decoder` interface. A single backend returns that implementation;
several backends form an ordered fallback chain (the input is buffered once and
replayed to each backend while accounting for buffered input under
`MaxMemoryBytes`). Everything in the public API is pure Go and never spawns a
process.

```go
dec, err := codec.NewDecoder(codec.Config{
	Backends:      []codec.Backend{codec.BackendDjpeg, codec.BackendStdlib},
	Options:       []djpeg.Option{djpeg.WithCompatibility(djpeg.CompatibilityPopplerPDF)},
	MaxInputBytes: 64 << 20, // optional input size cap
})
if err != nil {
	panic(err)
}
res, err := dec.DecodeRasterContext(ctx, input)
// res.Raster holds the pixels, res.Backend the backend that decoded them.
```

Both backends return Gray8, RGB24 or CMYK32 rasters. CMYK32 samples keep the
libjpeg raw polarity (Adobe files store inverted CMYK, 0 = full ink), and
`DecodeConfig` streams headers up to SOS and reports consistent Adobe/component
metadata. `BackendStdlib` returns `djpeg.ErrUnsupported` for options it cannot
honor (scaling, quantization, raw output, ...), so a fallback chain moves on to
the next backend.

### ImageMagick (internal, parity checks only)

`internal/magick` wraps the ImageMagick CLI (`convert`/`magick`) as a reference
decoder. It is used only by this repository's tests to judge rendering parity
with the Go decoder. It is an `internal` package, so other modules cannot import
it, and `codec` neither imports it nor offers a backend or `Config` field for it.

```bash
go test ./internal/magick -run 'TestRenderingParity|TestRealMagick' -v
```

The tests skip when ImageMagick is missing (`DJPEG_MAGICK_BINARY` overrides the
binary). Parity is measured against `CompatibilityLibjpegTurbo`, the profile meant
to match ImageMagick/Poppler output.

## Verification

Run the Go test suite, vet, and race detector:

```bash
make vet
make test
go test -race -count=1 ./...
```

`go test ./...` includes the behavior-golden suite
(`tests/behavior_golden_test.go`, ~3,500 pinned cases), cross-encoding
correctness tests, adversarial hardening suites across every package, and
architecture-rule tests (`internal/archtest`). After an intentional behavior
change, re-record with `go test ./tests -run 'TestBehaviorGolden$' -update-golden`
and review the diff.

Run the public-API fuzzer:

```bash
go test -fuzz=^FuzzDecodeRasterPublicAPI$ -fuzztime=30s .
```

Run the ImageMagick parity tests (skipped when ImageMagick is missing):

```bash
go test ./internal/magick -run 'TestRenderingParity|TestRealMagick'
```

Run exact parity against an IJG 9f C reference (requires a pristine local
build or installed `djpeg`; see Upstream):

```bash
go build -o /tmp/djpeg_go_exact100 ./cmd/djpeg
scripts/exact100_compare.py \
  --mode both \
  --go-djpeg /tmp/djpeg_go_exact100 \
  --quiet-ok
```

Run the C-vs-Go performance comparison (same C reference requirement;
[docs/performance.md](docs/performance.md) holds the latest Go and
cross-library benchmarks):

```bash
scripts/benchmark.sh --mode both --warmup 1 --repeat 5
```

## Repository Layout

- package root (`github.com/dh-kam/djpeg-go`): public Go library API
- `codec`: SDK facade (backend factory, fallback chain, context and size limits)
- `cmd/djpeg`: command-line interface compatible with the `djpeg` workflow
- `internal/djpegcli`: Cobra command orchestration for the CLI
- `internal/decoder`: decompression session (use-case layer)
- `internal/domain`: shared vocabulary (color spaces, tables, constants, zigzag)
- `internal/marker`: marker parsing and decompressor metadata
- `internal/entropy`: Huffman (sequential and progressive) and arithmetic decoding
- `internal/idct`: inverse DCT implementations and the per-block dispatcher
- `internal/colorconv`: color conversion lookup tables
- `internal/render`: upsampling and color conversion to output rows
- `internal/output`: PPM/PGM, BMP, GIF, Targa, and RLE output writers
- `internal/portable`: header scanner and raster conversion helpers for `codec`
- `internal/archtest`: enforces the dependency rule between layers
- `internal/magick`: ImageMagick reference decoder for parity tests only
- `tests`: integration, CLI, parity, golden behavior, benchmark tests and shared fixtures
- `scripts`: parity and performance harnesses, fixture generator
- `docs`: [architecture](docs/architecture.md), [stability](docs/stability.md), [known-issues](docs/known-issues.md), [library-api](docs/library-api.md), [examples](docs/examples.md), [performance](docs/performance.md), [exact-100-result](docs/exact-100-result.md) (historical), and `docs/images/` (visual diff assets)
- `jpeg-9f`: upstream IJG reference source

## CI and Release

GitHub Actions runs a `gofmt` check, `make vet`, `make test`, command builds,
and a `-race` job on each push and pull request (with `persist-credentials: false`
and read-only permissions). The manual Release workflow (run from `main` via
*Actions > Release*) splits read-only verification (`verify`) from artifact
publishing (`release`), computes the next bump-up tag, builds static release
binaries for Linux, macOS, and Windows on amd64/arm64, writes `SHA256SUMS`,
creates the git tag, publishes the GitHub release with generated notes, and
warms the Go module proxy so `go get github.com/dh-kam/djpeg-go@<tag>` works
immediately.

## License

The original Go code in this repository is licensed under the MIT License. See
[LICENSE](LICENSE).

Portions are derived from or based on the Independent JPEG Group's software and
remain subject to the IJG license conditions. In particular, this software is
based in part on the work of the Independent JPEG Group. See
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) and `jpeg-9f/README`.
