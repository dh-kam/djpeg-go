# Performance

Measured 2026-12-25 on Linux x86-64, Intel Core i7-12700K (20 logical CPUs),
corpus `tests/testdata/random100/*.jpg` (100 baseline images,
20,023,823 input bytes, 21,262,941 output pixels).

## Go benchmark

```bash
go test ./tests \
  -run '^$' \
  -bench '^BenchmarkDecompressRandom100(Default|NoSmooth)$' \
  -benchmem \
  -benchtime=5x \
  -count=1
```

One operation decodes the whole corpus to PPM via `djpegcli.Decompress`.

| Benchmark | Time/op | Bytes/op | Allocs/op |
|---|---:|---:|---:|
| `BenchmarkDecompressRandom100Default` | 317 ms | 6.33 MB | 6,764 |
| `BenchmarkDecompressRandom100NoSmooth` | 290 ms | 5.41 MB | 6,863 |

History on the same machine:

- Pre-refactoring baseline: 472 ms / 445 ms
- First profile-driven pass (branchless AC sign extension, local bit buffer, hoisted chroma terms): 374 ms / 336 ms (~172 MB / 146 MB after hardening pass, ~52.8k allocs)
- Second optimization & streaming pass (iMCU-row ring streaming, pooled scan buffers, SWAR multi-byte Huffman refill + packed lookahead table, IDCT16x16 AC-zero shortcuts + BCE, specialized 1:1/2:1 renderer loops, shared constant lookup tables, reused scanline slice wrappers): **317 ms / 290 ms (-17% / -15% CPU, -96% bytes, -87% allocs)** with identical decoded pixels across all golden and ImageMagick parity suites.

### Profile-driven optimizations

- **iMCU-row ring-buffer streaming** (`internal/decoder`, `internal/render.Renderer.RowWindow`):
  sequential single-scan decodes keep only 1 iMCU row (or 3 when 2× vertical fancy
  upsampling needs neighbor context rows) instead of full-image component planes,
  releasing `scanData` as soon as the last iMCU row is decoded.
- **Pooled scan-segment buffers & shared constant tables**:
  `scanDataPool` (with source-length pre-sizing when available) eliminates slice-growth
  churn while preserving exact `memoryBudget` enforcement; immutable range-limit and
  `colorconv` tables are shared across sessions; per-row `[][]byte` wrappers are reused.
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

`scripts/perf_compare.py` times the CLI against an IJG 9f `djpeg` binary:

```bash
go build -o /tmp/djpeg_go_perf ./cmd/djpeg
scripts/perf_compare.py --go-djpeg /tmp/djpeg_go_perf --mode both --warmup 1 --repeat 5
```

It needs a C reference build, which this repository does not provide (the
bundled `jpeg-9f/` tree is not buildable as shipped; see
[known-issues.md](known-issues.md)). The last measurement against a C build,
taken on 2026-05-08 with the same CPU, decoded the corpus to PPM in about 0.78 s
with Go versus 0.40 s with C (default smooth, ratio 1.95) and 0.75 s versus
0.37 s (`-nosmooth`, ratio 2.03). Treat these as historical: the pipeline has
changed since, and `perf_compare.py` should be re-run against a fresh C build
to update them.
