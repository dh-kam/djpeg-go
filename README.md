# djpeg-go

`djpeg-go` is a Pure Go port of the JPEG decompressor path from the
Independent JPEG Group's JPEG software. The library goal is a libjpeg-compatible
decompressor API; the `cmd/djpeg` binary is a CLI compatibility and debug tool
built on top of that API. The current reference upstream is IJG libjpeg 9f,
released on 14-Jan-2024.

The decoder is implemented in Go and does not link to libjpeg at runtime. The
local `jpeg-9f/` tree is kept as an upstream reference for parity and
performance testing.

## Status

- All JPEG coding processes are supported and covered by tests: baseline,
  extended sequential and progressive, each with Huffman or arithmetic entropy
  coding (scanlines, raw components and coefficients).
- PPM/PGM output is the most thoroughly verified CLI output path.
- BMP, Targa, RLE, and limited GIF writer code exists, but exact parity is
  currently measured against PPM/PGM output.
- `CompatibilityLibjpegTurbo` (alias-in-behavior: `CompatibilityPopplerPDF`) is pixel-exact with libjpeg-turbo 2.1 (ImageMagick 7) on
  the random100 corpus and the fixture corpus (all sampling layouts, progressive,
  arithmetic, restart intervals); see [docs/known-issues.md](docs/known-issues.md).
- Exact-100 parity against IJG 9f `djpeg -dct int` is currently achieved for
  the `tests/testdata/random100` corpus in both default smooth and `--nosmooth`
  modes.

API tiers, versioning and compatibility promises: [docs/stability.md](docs/stability.md).

See [docs/exact-100-result.md](docs/exact-100-result.md) and
[docs/performance.md](docs/performance.md) for the latest measured results.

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
make linux-amd64-release VERSION=v0.1.0-202605.1-9f
```

Build all release targets:

```bash
make release VERSION=v0.1.0-202605.1-9f
```

Release tags use `vSEMVER-YYYYMM.seq-upstreamversion`, for example
`v0.1.0-202605.1-9f`. To print the next tag for the current month:

```bash
make bump-up SEMVER=0.1.0 UPSTREAM_VERSION=9f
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

Use raw pixels when exact byte layout matters:

```go
raster, err := libjpeg.DecodeRaster(
	input,
	libjpeg.WithCompatibility(libjpeg.CompatibilityPopplerPDF),
)
if err != nil {
	return err
}
// raster.Pix is top-down Gray8 or RGB24 data with raster.Stride bytes per row.
```

The import path still reflects the current repository name. The examples alias
the root package as `libjpeg` because the public API is the Poppler/go-pdf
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

Write to a file:

```bash
./dist/djpeg-linux-amd64-debug --ppm --outfile output.ppm input.jpg
```

More examples are in [docs/examples.md](docs/examples.md). The public Go
library facade is documented in [docs/library-api.md](docs/library-api.md).

## Backend Factory (`codec`) — recommended SDK entry point

The `codec` subpackage puts the pure-Go decoder and Go's `image/jpeg` behind
one `codec.Decoder` interface. A single backend returns that implementation;
several backends form an ordered fallback chain (the input is buffered once and
replayed to each backend). Everything in the public API is pure Go and never
spawns a process.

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
`DecodeConfig` reports consistent Adobe/component metadata. `BackendStdlib`
returns `djpeg.ErrUnsupported` for options it cannot honor (scaling,
quantization, raw output, ...), so a fallback chain moves on to the next backend.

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

Run the Go test suite:

```bash
make test
make vet
```

`go test ./...` includes the behavior-golden suite
(`tests/behavior_golden_test.go`, ~3,500 pinned cases), cross-encoding
correctness tests and architecture-rule tests (`internal/archtest`). After an
intentional behavior change, re-record with
`go test ./tests -run 'TestBehaviorGolden$' -update-golden` and review the diff.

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
[docs/performance.md](docs/performance.md) holds Go-only numbers measured with
`go test -bench`):

```bash
go build -o /tmp/djpeg_go_perf ./cmd/djpeg
scripts/perf_compare.py \
  --go-djpeg /tmp/djpeg_go_perf \
  --mode both \
  --warmup 1 \
  --repeat 5
```

## Repository Layout

- package root (`github.com/dh-kam/djpeg-go`): public Go library API
- `codec`: SDK facade (backend factory, fallback chain, context and size limits)
- `cmd/djpeg`: command-line interface compatible with the `djpeg` workflow
- `internal/djpegcli`: Cobra/Viper command orchestration for the CLI
- `internal/decoder`: decompression session (use-case layer)
- `internal/domain`: shared vocabulary (color spaces, tables, constants, zigzag)
- `internal/marker`: marker parsing and decompressor metadata
- `internal/entropy`: Huffman (sequential and progressive) and arithmetic decoding
- `internal/idct`: inverse DCT implementations and the per-block dispatcher
- `internal/colorconv`: color conversion lookup tables
- `internal/render`: upsampling and color conversion to output rows
- `internal/output`: PPM/PGM, BMP, GIF, Targa, and RLE output writers
- `internal/archtest`: enforces the dependency rule between layers
- `internal/magick`: ImageMagick reference decoder for parity tests only
- `tests`: integration, CLI, parity, golden behavior, benchmark tests and shared fixtures
- `scripts`: parity and performance harnesses, fixture generator
- `docs`: [architecture](docs/architecture.md), [stability](docs/stability.md), [known-issues](docs/known-issues.md), [library-api](docs/library-api.md), [examples](docs/examples.md), [performance](docs/performance.md), [exact-100-result](docs/exact-100-result.md) (historical)
- `jpeg-9f`: upstream IJG reference source and local C reference build

## CI and Release

GitHub Actions runs a gofmt check, `make vet`, `make test`, command builds and
a `-race` job on each push and pull request. The manual Release workflow (run
from `main` via *Actions > Release*) re-runs vet, tests and the race detector,
computes the next bump-up tag, builds static release binaries for Linux, macOS,
and Windows on amd64/arm64, writes `SHA256SUMS`, creates the git tag, publishes
the GitHub release with generated notes, and warms the Go module proxy so
`go get github.com/dh-kam/djpeg-go@<tag>` works immediately.

## License

The original Go code in this repository is licensed under the MIT License. See
[LICENSE](LICENSE).

Portions are derived from or based on the Independent JPEG Group's software and
remain subject to the IJG license conditions. In particular, this software is
based in part on the work of the Independent JPEG Group. See
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) and `jpeg-9f/README`.
