# Performance

Measured **2026-12-27** on Linux x86-64, Intel Core i7-12700K (pinned to a single
P-core via `taskset -c 0` to eliminate P/E-core scheduling jitter), Go 1.25.7,
single-threaded per-image decoding.

## In-repo Go benchmark (`random100`)

Corpus: `tests/testdata/random100/*.jpg` (100 baseline images,
20,023,823 input bytes, 21,262,941 output pixels).

```bash
taskset -c 0 go test ./tests \
  -run '^$' \
  -bench '^BenchmarkDecompressRandom100(Default|NoSmooth)$' \
  -benchmem \
  -benchtime=5x \
  -count=3
```

One operation decodes the whole corpus to PPM via `djpegcli.Decompress`
(median of 3 runs):

| Benchmark | Time/op | Throughput | Bytes/op | Allocs/op |
|---|---:|---:|---:|---:|
| `BenchmarkDecompressRandom100Default` | **224.6 ms** | 94.7 MP/s | 3.24 MB | 2,611 |
| `BenchmarkDecompressRandom100NoSmooth` | **199.5 ms** | 106.6 MP/s | 3.24 MB | 2,711 |

History on the same machine:

- Pre-refactoring baseline: 472 ms / 445 ms
- First profile-driven pass (branchless AC sign extension, local bit buffer, hoisted chroma terms): 374 ms / 336 ms (~172 MB / 146 MB after hardening pass, ~52.8k allocs)
- Second optimization & streaming pass (iMCU-row ring streaming, pooled scan buffers, SWAR multi-byte Huffman refill + packed lookahead table, IDCT16x16 AC-zero shortcuts + BCE, specialized 1:1/2:1 renderer loops, shared constant lookup tables, reused scanline slice wrappers): 317 ms / 290 ms (-17% / -15% CPU, -96% bytes, -87% allocs)
- Post adversarial hardening (Round 1 + Round 2: unified `MaxMemoryBytes`, cooperative cancellation, Huffman marker-hit latching, atomic DHT/DQT staging, renderer scratch & CLI accounting): 299.4–309.2 ms / 278.3–288.5 ms (zero throughput regression; exact pixel parity across all golden and ImageMagick suites)
- Third pure-Go optimization pass (Phases 1–5: 64-bit MSB-aligned Huffman buffer + combined sequential `acFast` lookahead + `naturalOrder128` BCE + prebuilt Annex K & pooled custom tables; single-pass zero-scratch fused fancy YCC→RGB + power-of-2 ring indexing; flat-plane fused IDCT with `dcOnly` fast path + sparse single-MCU clearing + hoisted per-iMCU-row plans; `Peek`+`IndexByte` scan reading, pooled `bufio.Reader`/streaming planes, inline `marker.Decompressor` storage, batched facade/CLI scanlines; zero-copy in-place progressive AC decoding + 64-bit MSB progressive Huffman): **224.6 ms / 199.5 ms** (**-25% / -28% CPU**, **-54% / -47% bytes**, **-62% allocs**; progressive **-21% to -25% CPU**, **-99.1% allocs**).

## Cross-library comparison

All libraries decoded the exact same in-memory JPEG byte slices single-threaded
on the same i7-12700K P-core (`taskset -c 0`; Go: median of 3 × `benchtime=5x`;
Pillow: median of 15–25 in-memory `Image.open(BytesIO).load()` runs; WASM
runtime in `gen2brain/jpegli` pre-initialized via `jpegli.Init()` outside timing).

### Corpus 1: `random100` (high-entropy baseline, 100 images, 20.02 MB, 21.26M px)

| Library / Mode | Implementation | Output | Median Time | Throughput | Ratio vs `djpeg-go` Default | Heap Alloc / op | Allocs / op |
|---|---|---|---:|---:|---:|---:|---:|
| Pillow 12.1.1 (`libjpeg-turbo 2.1.5`) | Native C + x86-64 SIMD | RGB24 | 158.0 ms | 134.6 MP/s | 0.67× (1.48× faster) | — (C heap) | — |
| `djpeg-go` (`DecodeRaster` + `WithFast`) | Pure Go | RGB24 | 196.8 ms | 108.0 MP/s | 0.84× | 67.4 MB | 2,338 |
| `djpeg-go` (`DecodeRaster` + `WithNoSmooth`) | Pure Go | RGB24 | 205.7 ms | 103.4 MP/s | 0.88× | 67.3 MB | 2,238 |
| `djpeg-go` (`DecodeRaster`, `CompatibilityLibjpegTurbo`) | Pure Go | RGB24 | 221.8 ms | 95.9 MP/s | 0.95× | 67.3 MB | 2,238 |
| `djpeg-go` (Streaming `ReadScanlines`, Default) | Pure Go | RGB24 row | 225.9 ms | 94.1 MP/s | 0.96× | **3.15 MB** | **2,011** |
| **`djpeg-go` (`DecodeRaster`, Default IJG 9f)** | **Pure Go** | **RGB24** | **234.1 ms** | **90.8 MP/s** | **1.00×** | **67.3 MB** | **2,241** |
| `gen2brain/jpegli` v0.4.2 | Go + WASM (`wazero`) | `*image.YCbCr` | 408.4 ms | 52.1 MP/s | 1.74× | 331.8 MB | 50,460 |
| Go stdlib `image/jpeg` (`jpeg.Decode` raw) | Pure Go | `*image.YCbCr` | 479.0 ms | 44.4 MP/s | 2.05× | 42.5 MB | 540 |
| Go stdlib `image/jpeg` → RGB24 (`codec.BackendStdlib`) | Pure Go | RGB24 | 596.8 ms | 35.6 MP/s | 2.55× | 151.9 MB | 3,522 |

### Corpus 2: Photographic & PDF diagram pair (GeoTopo 359×372 + IJG Rose 227×149, ×50 = 8.37M px)

| Library / Mode | Implementation | Output | Median Time | Throughput | Ratio vs `djpeg-go` Default | Heap Alloc / op | Allocs / op |
|---|---|---|---:|---:|---:|---:|---:|
| Pillow 12.1.1 (`libjpeg-turbo 2.1.5`) | Native C + x86-64 SIMD | RGB24 | 17.4 ms | 481.0 MP/s | 0.41× (2.42× faster) | — (C heap) | — |
| `djpeg-go` (`DecodeRaster` + `WithFast`) | Pure Go | RGB24 | 33.8 ms | 247.3 MP/s | 0.80× | 27.2 MB | 2,320 |
| `djpeg-go` (`DecodeRaster` + `WithNoSmooth`) | Pure Go | RGB24 | 34.6 ms | 241.7 MP/s | 0.82× | 27.1 MB | 2,220 |
| **`djpeg-go` (`DecodeRaster`, Default IJG 9f)** | **Pure Go** | **RGB24** | **42.1 ms** | **198.9 MP/s** | **1.00×** | **27.1 MB** | **2,216** |
| `djpeg-go` (`DecodeRaster`, `CompatibilityLibjpegTurbo`) | Pure Go | RGB24 | 42.9 ms | 195.1 MP/s | 1.02× | 27.1 MB | 2,220 |
| Go stdlib `image/jpeg` (`jpeg.Decode` raw) | Pure Go | `*image.YCbCr` | 56.3 ms | 148.6 MP/s | 1.34× | 15.3 MB | 600 |
| `gen2brain/jpegli` v0.4.2 | Go + WASM (`wazero`) | `*image.YCbCr` | 74.0 ms | 113.0 MP/s | 1.76× | 135.1 MB | 49,820 |
| Go stdlib `image/jpeg` → RGB24 (`codec.BackendStdlib`) | Pure Go | RGB24 | 101.7 ms | 82.3 MP/s | 2.42× | 43.3 MB | 2,900 |

### Corpus 3: Progressive JPEG (20 photos from `random100`, 3.45 MB, 3.77M px)

First 20 images of `random100` re-encoded as multi-scan progressive JPEGs
(`magick <in> -interlace Plane -quality 85`, 3,767,280 output pixels):

| Library / Mode | Implementation | Output | Median Time | Throughput | Ratio vs `djpeg-go` Default | Heap Alloc / op | Allocs / op |
|---|---|---|---:|---:|---:|---:|---:|
| Pillow 12.1.1 (`libjpeg-turbo 2.1.5`) | Native C + x86-64 SIMD | RGB24 | 84.0 ms | 44.8 MP/s | 0.69× (1.46× faster) | — (C heap) | — |
| `djpeg-go` (`DecodeRaster`, `CompatibilityLibjpegTurbo`) | Pure Go | RGB24 | 120.6 ms | 31.2 MP/s | 0.99× | 36.6 MB | 1,080 |
| **`djpeg-go` (`DecodeRaster`, Default IJG 9f)** | **Pure Go** | **RGB24** | **122.4 ms** | **30.8 MP/s** | **1.00×** | **40.4 MB** | **1,086** |
| Go stdlib `image/jpeg` (`jpeg.Decode` raw) | Pure Go | `*image.YCbCr` | 157.0 ms | 24.0 MP/s | 1.28× | 40.4 MB | 256 |
| Go stdlib `image/jpeg` → RGB24 (`codec.BackendStdlib`) | Pure Go | RGB24 | 178.4 ms | 21.1 MP/s | 1.46× | 59.5 MB | 849 |

### CLI batch throughput (`random100`, 100 process invocations → PPM)

Measured as median of 5 full-corpus runs after 1 full-corpus warmup on P-core 0,
using a stripped release binary (`go build -trimpath -ldflags='-s -w' ./cmd/djpeg`):

| CLI Command | Median Time (100 files) | Ratio vs `djpeg-go` Default |
|---|---:|---:|
| `djpeg-go --fast --ppm` | **329.7 ms** | 0.89× |
| `djpeg-go --dct int --nosmooth --ppm` | **338.1 ms** | 0.92× |
| `djpeg-go --compatibility libjpeg-turbo --ppm` | **353.4 ms** | 0.96× |
| `djpeg-go --dct int --ppm` (default) | **369.0 ms** | 1.00× |
| ImageMagick 7.1.2-18 (`magick <in> ppm:-`) | 432.0 ms | 1.17× slower |

### Visual pixel diff vs `libjpeg-turbo 2.1.5`

See [diff-geotopo-p76.png](images/diff-geotopo-p76.png) and
[diff-ijg-rose.png](images/diff-ijg-rose.png) for ×10 amplified pixel diff
heatmaps comparing `djpeg-go` (`CompatibilityLibjpegTurbo` and Default IJG 9f),
Go stdlib `image/jpeg`, and `gen2brain/jpegli` against `libjpeg-turbo 2.1.5`.

## Profile-driven optimizations

- **64-bit MSB-aligned Huffman + combined sequential AC lookahead** (`internal/entropy`):
  `DecodeMCUSequentialFast` keeps a 64-bit MSB-aligned bit buffer with 4-byte
  SWAR `0xFF`-free refill, a 10-bit combined `acFast` table returning
  `(val, run, totalBits)` in a single lookup, inline `maxCodeLJ` long-code
  decoding, `naturalOrder128[k&127]` zero-BCE zigzag writes, prebuilt immutable
  ITU-T T.81 Annex K tables, and pooled custom derived tables; progressive
  decoders (`DCFirst`/`ACFirst`/`DCRefine`/`ACRefine`) use the same 64-bit
  MSB buffer and SWAR refill with `lookFast`/`maxCodeLJ`.
- **Single-pass zero-scratch fused rendering & power-of-2 ring buffers**
  (`internal/render`, `internal/colorconv`, `internal/decoder`):
  `yccFancyH2V2ToRGB`, `yccFancyH2V1ToRGB`, and `yccFancyH1V2ToRGB` fuse
  triangle chroma upsampling and YCbCr→RGB conversion into one pass without
  intermediate chroma buffers; `sharedClamp [2048]byte` and compact
  `[256]int16/int32` YCC tables eliminate clamping/indexing BCE; streaming ring
  buffers use power-of-2 slot heights (`r & (n-1)`) and pooled flat planes when
  `MaxMemoryBytes == 0`.
- **Flat-plane fused IDCT & sparse single-MCU pipeline** (`internal/idct`,
  `internal/decoder`): `BlockFlat(..., dcOnly)` writes straight into contiguous
  component planes with `dcOnly` fast fills, `PutUint64` 8-byte DC row
  broadcasts, bitwise-OR AC-zero checks, and fused Pass 1/Pass 2 loops while
  preserving `int64` arithmetic and `globalRangeLimitTable` clamping for 16-bit
  DQT safety; `decodeIMCURow` hoists per-iMCU-row geometry (`compRowPlan`) and
  reuses an L1D-hot `blocksBuf` with sparse dirty-bit clearing.
- **Zero-copy progressive decoding & low-allocation I/O/facades**
  (`internal/decoder`, `internal/marker`, `codec`, `internal/djpegcli`,
  `internal/output`): aliasing internal `CoefficientBlock = domain.Block`
  decodes single-block progressive scans in place and eliminates 128 B/block
  IDCT copies; `readScanDataBuffered` scans `bufio.Reader.Peek` windows in
  place via `bytes.IndexByte`; `bufio.Reader` (32 KiB) and CLI scanline buffers
  are pooled safely; `marker.Decompressor` embeds internal state/tables inline;
  one-shot and CLI scanline reads batch 16–32 rows per call.

Safety net: `TestDecodeMCUSequentialMatchesReference` and
`TestDecodeMCUSequentialFastMatchesReference` (3,000 randomized marker-laden
streams each), `TestFillBitBufferSWARMatchesByteByByte`,
`TestDispatcherBlockFlatMatchesBlock`, `TestRowWindowMatchesFullPlane`,
`TestReplicateRowMatchesPerPixelConversion`, `TestBehaviorGolden` (~3,500
cases), `internal/magick` (100/100 pixel-exact against ImageMagick 7),
`internal/archtest`, `-race`, and `FuzzDecodeRasterPublicAPI` protect
correctness, parity, and safety invariants.

Remaining CPU split on `random100` (default profile): Huffman decoding ~41%,
integer IDCT (8×8 + 16×16) ~38%, YCC→RGB rendering ~15%, routing/I/O/runtime
~6%. Per-image parallelism is deliberately omitted because callers such as PDF
renderers already decode many images concurrently.

## Profiling

```bash
go test ./tests -run '^$' -bench '^BenchmarkDecompressRandom100Default$' \
  -benchmem -benchtime=5x -count=1 \
  -cpuprofile /tmp/cpu.pprof -memprofile /tmp/mem.pprof
go tool pprof -top -nodecount=20 /tmp/cpu.pprof
go tool pprof -top -alloc_space -nodecount=20 /tmp/mem.pprof
```

Profiles are not committed: they go stale with every change.

## Comparison with the IJG C decoder

`scripts/benchmark.sh` builds `cmd/djpeg` into a temporary directory and runs
`scripts/perf_compare.py` against an IJG 9f `djpeg` binary:

```bash
scripts/benchmark.sh --mode both --warmup 1 --repeat 5
```

It needs a C reference build, which this repository does not provide (the
bundled `jpeg-9f/` tree is not buildable as shipped; see
[known-issues.md](known-issues.md)). The last measurement against a C build,
taken on 2026-05-08 with the same CPU, decoded the corpus to PPM in about 0.78 s
with Go versus 0.40 s with C (default smooth, ratio 1.95) and 0.75 s versus
0.37 s (`-nosmooth`, ratio 2.03). Treat these as historical: the pipeline has
since sped up significantly (see the CLI and in-process tables above), and
`perf_compare.py` should be re-run against a fresh C build to update the direct
IJG 9f CLI ratio.
