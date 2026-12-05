# Performance

Measured 2026-12-05 on Linux x86-64, Intel Core i7-12700K (20 logical CPUs),
Go 1.26.8, corpus `tests/testdata/random100/*.jpg` (100 baseline images,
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

One operation decodes the whole corpus to rasters.

| Benchmark | Time/op | Bytes/op | Allocs/op |
|---|---:|---:|---:|
| `BenchmarkDecompressRandom100Default` | 374 ms | 95.4 MB | 51,467 |
| `BenchmarkDecompressRandom100NoSmooth` | 336 ms | 69.7 MB | 51,559 |

History on the same machine: the code base before the architecture refactoring
gave 472 ms / 445 ms, so the restructuring itself was performance neutral
(488 ms / 466 ms). The profile-driven pass below then brought it to 374 ms /
336 ms (-23% / -28%) with no output change (golden, ImageMagick parity and the
differential tests pass unchanged).

### Profile-driven optimizations

- **Branch-free sign extension for AC coefficients** (`huffExtendBranchless`):
  the sign of an AC coefficient is close to random, so the `if x < 1<<(s-1)`
  of `HuffExtend` mispredicted about half the time. This alone is ~20%.
- **Bit buffer kept in locals** in `entropy.DecodeMCUSequential` (written back
  only around slow paths) with the lookahead fast path inlined: ~4%.
- **Chroma terms hoisted per chroma sample** in the renderer
  (`replicateRow`, `emitUpsampled`): the R/G/B chroma contributions do not
  depend on luma, so they are looked up once per chroma sample, and the
  per-pixel division is gone: ~1-2%.

Safety net: `TestDecodeMCUSequentialMatchesReference` compares the optimized
decoder with the original straightforward port (`huffman_ref_test.go`) on
random tables and random, marker-laden, truncated data, including all mutated
state; `TestReplicateRowMatchesPerPixelConversion` and
`TestHuffExtendBranchlessMatchesHuffExtend` do the same for the other two.

Sequence of work that matters for speed, in order of expected payoff:

- Memory is dominated by full-image component planes: the decoder decodes all
  MCU rows into component buffers and serves scanlines from them. Streaming
  by iMCU row would cut that, but the fancy upsampling needs context rows and
  restart markers need care, so it must be done against the golden test.
- The entropy-coded segment is read into memory before decoding
  (`readAllScanData`).
- Remaining CPU split on random100 (default profile): Huffman decoding ~45%,
  YCC to RGB ~20%, integer IDCT ~20%. Per-image parallelism was deliberately
  not added: callers such as pdf-go already decode many images concurrently.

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
