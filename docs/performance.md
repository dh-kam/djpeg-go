# Performance

Measured **2026-12-27** on Linux x86-64, Intel Core i7-12700K (20 logical CPUs),
Go 1.25.7, single-threaded per-image decoding.

## In-repo Go benchmark (`random100`)

Corpus: `tests/testdata/random100/*.jpg` (100 baseline images,
20,023,823 input bytes, 21,262,941 output pixels).

```bash
go test ./tests \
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
| `BenchmarkDecompressRandom100Default` | **309.2 ms** | 68.8 MP/s | 7.06 MB | 6,965 |
| `BenchmarkDecompressRandom100NoSmooth` | **288.5 ms** | 73.7 MP/s | 6.14 MB | 7,066 |

History on the same machine:

- Pre-refactoring baseline: 472 ms / 445 ms
- First profile-driven pass (branchless AC sign extension, local bit buffer, hoisted chroma terms): 374 ms / 336 ms (~172 MB / 146 MB after hardening pass, ~52.8k allocs)
- Second optimization & streaming pass (iMCU-row ring streaming, pooled scan buffers, SWAR multi-byte Huffman refill + packed lookahead table, IDCT16x16 AC-zero shortcuts + BCE, specialized 1:1/2:1 renderer loops, shared constant lookup tables, reused scanline slice wrappers): 317 ms / 290 ms (-17% / -15% CPU, -96% bytes, -87% allocs)
- Post adversarial hardening (Round 1 + Round 2: unified `MaxMemoryBytes`, cooperative cancellation, Huffman marker-hit latching, atomic DHT/DQT staging, renderer scratch & CLI accounting): **309.2 ms / 288.5 ms** (zero throughput regression; exact pixel parity across all golden and ImageMagick suites).

## Cross-library comparison

All libraries decoded the exact same in-memory JPEG byte slices single-threaded
on the same i7-12700K machine (Go: median of 3 × `benchtime=5x`; Pillow:
median of 15–25 in-memory `Image.open(BytesIO).load()` runs; WASM runtime in
`gen2brain/jpegli` pre-initialized via `jpegli.Init()` outside timing).

### Corpus 1: `random100` (high-entropy baseline, 100 images, 20.02 MB, 21.26M px)

| Library / Mode | Implementation | Output | Median Time | Throughput | Ratio vs `djpeg-go` Default | Heap Alloc / op | Allocs / op |
|---|---|---|---:|---:|---:|---:|---:|
| Pillow 12.1.1 (`libjpeg-turbo 2.1.5`) | Native C + x86-64 SIMD | RGB24 | 162.1 ms | 131.2 MP/s | 0.52× (1.91× faster) | — (C heap) | — |
| `djpeg-go` (`DecodeRaster` + `WithFast`) | Pure Go | RGB24 | 285.9 ms | 74.4 MP/s | 0.92× | 70.2 MB | 6,724 |
| `djpeg-go` (`DecodeRaster` + `WithNoSmooth`) | Pure Go | RGB24 | 294.4 ms | 72.2 MP/s | 0.95× | 71.5 MB | 6,330 |
| **`djpeg-go` (`DecodeRaster`, Default IJG 9f)** | **Pure Go** | **RGB24** | **309.7 ms** | **68.7 MP/s** | **1.00×** | **71.0 MB** | **6,325** |
| `djpeg-go` (Streaming `ReadScanlines`, Default) | Pure Go | RGB24 row | 311.5 ms | 68.3 MP/s | 1.01× | **6.90 MB** | **6,108** |
| `djpeg-go` (`DecodeRaster`, `CompatibilityLibjpegTurbo`) | Pure Go | RGB24 | 318.2 ms | 66.8 MP/s | 1.03× | 72.7 MB | 6,483 |
| `gen2brain/jpegli` v0.4.2 | Go + WASM (`wazero`) | `*image.YCbCr` | 420.8 ms | 50.5 MP/s | 1.36× | 331.9 MB | 50,497 |
| Go stdlib `image/jpeg` (`jpeg.Decode` raw) | Pure Go | `*image.YCbCr` | 484.0 ms | 43.9 MP/s | 1.56× | 42.5 MB | 540 |
| Go stdlib `image/jpeg` → RGB24 (`codec.BackendStdlib`) | Pure Go | RGB24 | 604.0 ms | 35.2 MP/s | 1.95× | 151.9 MB | 3,522 |

### Corpus 2: Photographic & PDF diagram pair (GeoTopo 359×372 + IJG Rose 227×149, ×50 = 8.37M px)

| Library / Mode | Implementation | Output | Median Time | Throughput | Ratio vs `djpeg-go` Default | Heap Alloc / op | Allocs / op |
|---|---|---|---:|---:|---:|---:|---:|
| Pillow 12.1.1 (`libjpeg-turbo 2.1.5`) | Native C + x86-64 SIMD | RGB24 | 22.3 ms | 376.1 MP/s | 0.35× (2.86× faster) | — (C heap) | — |
| `djpeg-go` (`DecodeRaster` + `WithFast`) | Pure Go | RGB24 | 51.1 ms | 163.6 MP/s | 0.80× | 29.6 MB | 6,729 |
| `djpeg-go` (`DecodeRaster` + `WithNoSmooth`) | Pure Go | RGB24 | 51.5 ms | 162.6 MP/s | 0.81× | 29.5 MB | 6,331 |
| Go stdlib `image/jpeg` (`jpeg.Decode` raw) | Pure Go | `*image.YCbCr` | 61.8 ms | 135.5 MP/s | 0.97× | 15.3 MB | 600 |
| **`djpeg-go` (`DecodeRaster`, Default IJG 9f)** | **Pure Go** | **RGB24** | **63.8 ms** | **131.3 MP/s** | **1.00×** | **30.3 MB** | **6,327** |
| `djpeg-go` (`DecodeRaster`, `CompatibilityLibjpegTurbo`) | Pure Go | RGB24 | 70.3 ms | 119.0 MP/s | 1.10× | 31.8 MB | 6,528 |
| `gen2brain/jpegli` v0.4.2 | Go + WASM (`wazero`) | `*image.YCbCr` | 102.1 ms | 82.0 MP/s | 1.60× | 135.3 MB | 49,970 |
| Go stdlib `image/jpeg` → RGB24 (`codec.BackendStdlib`) | Pure Go | RGB24 | 115.4 ms | 72.5 MP/s | 1.81× | 43.3 MB | 2,901 |

### CLI batch throughput (`random100`, 100 process invocations → PPM)

Measured as median of 5 full-corpus runs after 1 full-corpus warmup, using a
stripped release binary (`go build -trimpath -ldflags='-s -w' ./cmd/djpeg`):

| CLI Command | Median Time (100 files) | Ratio vs `djpeg-go` Default |
|---|---:|---:|
| `djpeg-go --dct int --nosmooth --ppm` | **551.0 ms** | 0.95× |
| `djpeg-go --compatibility libjpeg-turbo --ppm` | **576.3 ms** | 1.00× |
| `djpeg-go --dct int --ppm` (default) | **577.2 ms** | 1.00× |
| ImageMagick 7.1.2-18 (`magick <in> ppm:-`) | 735.2 ms | 1.27× slower |

### Visual pixel diff vs `libjpeg-turbo 2.1.5`

See [diff-geotopo-p76.png](images/diff-geotopo-p76.png) and
[diff-ijg-rose.png](images/diff-ijg-rose.png) for ×10 amplified pixel diff
heatmaps comparing `djpeg-go` (`CompatibilityLibjpegTurbo` and Default IJG 9f),
Go stdlib `image/jpeg`, and `gen2brain/jpegli` against `libjpeg-turbo 2.1.5`.

## Profile-driven optimizations

- **iMCU-row ring-buffer streaming** (`internal/decoder`, `internal/render.Renderer.RowWindow`):
  sequential single-scan decodes keep only 1 iMCU row (or 3 when 2× vertical fancy
  upsampling needs neighbor context rows) instead of full-image component planes,
  releasing `scanData` as soon as the last iMCU row is decoded.
- **Pooled scan-segment buffers & shared constant tables**:
  `scanDataPool` (with source-length pre-sizing capped at 64 KiB) eliminates
  slice-growth churn while preserving exact `memoryBudget` enforcement;
  immutable range-limit and `colorconv` tables are shared across sessions;
  per-row `[][]byte` wrappers are reused.
- **Branch-free sign extension + SWAR multi-byte refill + packed lookahead**
  (`internal/entropy`): `huffExtendBranchless` avoids ~50% branch mispredictions on AC
  and DC sign bits; `fillBitBuffer` and `DecodeMCUSequential` refill 2/3/4 bytes in one
  word using a zero-false-positive SWAR `0xFF` check (`((^v - 0x01010101) & v & 0x80808080) == 0`);
  `lookFast [256]uint16` packs code length and symbol into a single L1 load.
- **IDCT & renderer hot loops** (`internal/idct`, `internal/render`):
  single-branch unsigned range clamping (`uint64(val) <= domain.RangeMask`), bounds-check
  elimination hints, Pass 1/Pass 2 zero-AC shortcuts in `IDCT16x16Impl`, and specialized
  1:1 / 2:1 YCbCr→RGB loops in `replicateRow` and `emitUpsampled`.

Safety net: `TestDecodeMCUSequentialMatchesReference` and
`TestFillBitBufferSWARMatchesByteByByte` verify the optimized Huffman path against
reference implementations on randomized marker-laden streams (including every mutated
state field); `TestRowWindowMatchesFullPlane`, `TestReplicateRowMatchesPerPixelConversion`,
`TestBehaviorGolden`, and `internal/magick` protect rendering and end-to-end parity.

Remaining CPU split on random100 (default profile): Huffman decoding ~55%,
integer IDCT (8×8 + 16×16) ~26%, YCC to RGB ~11%. Per-image parallelism was
deliberately not added: callers such as pdf-go already decode many images concurrently.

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
