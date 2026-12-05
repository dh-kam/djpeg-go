# Decoder Bugs Found by the Behavior Tests, and Known Limitations

Building the behavior golden test (`tests/behavior_golden_test.go`) with
fixtures the random100 corpus does not cover (progressive, arithmetic, 4:1:1,
BG-YCC, restart intervals, fast/float IDCT) exposed decoder bugs. random100 only
has baseline 4:4:4/4:2:0 files decoded with the default IDCT, which is why they
went unnoticed. All of them are fixed; `tests/correctness_test.go` keeps them
fixed with oracles that do not depend on the golden file.

## Fixed

| # | Area | Symptom | Cause |
|---|---|---|---|
| 1 | Arithmetic decoding (sequential and progressive) | `panic: slice bounds out of range` on every arithmetic-coded file; after avoiding the panic the pixels were wrong. | Ports of `decode_mcu`, `decode_mcu_DC_first` and `decode_mcu_AC_first` from `jdarith.c` dropped the magnitude start bit (`m := 0` instead of `m = arith_decode(...)`), truncated the statistics slice when the sign bit was 0 (`st = st[:1]`), and advanced `k` after storing an AC coefficient (jdarith.c reuses the bins of the same index for the next EOB test). |
| 2 | Progressive Huffman decoding | No error, but wrong coefficients and pixels from the first EOB run on. | In `DecodeMCUACFirst` and `DecodeMCUACRefine` the EOB-run extra bits were read into `r` and then `bitsLeft -= r` subtracted the *value* instead of the bit count. |
| 3 | `--dct fast` and `--dct float` | Saturated, near-binary images for every input. | The range-center offset that jidctfst.c and jidctflt.c fold into the DC term was missing, so the range-limit lookup was off by 128. |
| 4 | 4:1:1 sampling | `panic: index out of range` on non-fancy paths. | The inline chroma replication hard-coded `>> 1` instead of dividing by the real horizontal/vertical ratio (4 for 4:1:1). |
| 5 | Big-gamut YCC (`-bgycc`) | `panic: index out of range` on every decode. | `buildBgyccRGBTable` never filled the int-typed lookup tables the decoder reads. |
| 6 | Scaled 16x16 chroma IDCT with `--dct fast/float` | Different pixels than the progressive path and than ISLOW mode. | The baseline path used the generic scaled IDCT instead of `IDCT16x16Impl`; scaled sizes always use the ISLOW family (jddctmgr.c). |

| 7 | `CompatibilityPopplerPDF` vs libjpeg-turbo/ImageMagick | Only 9 of 100 random100 images were pixel-exact (up to 120 levels off at the right and bottom edges, ±1 elsewhere); 4:2:2 and 4:4:0 images differed throughout. | The fancy 2x2 filter read the block padding beyond the real chroma plane (and replicated the padded, not the last real, row); the 4:2:2 and 4:4:0 filters (`h2v1`, `h1v2`) were missing; the green channel used a float formula instead of libjpeg-turbo's fixed-point 0.34414/0.71414 tables. |
| 8 | Huffman decoder on input that ends without a marker, mid-code | `panic: index out of range` from `huffDecode` when called directly on truncated data (the decoder pipeline always terminates scan data, so it was not reachable through the public API). | `fillBitBuffer` reports success with fewer bits than requested at end of data; `huffDecode` then shifted by a negative count. It now returns `ErrSuspension`. |

Item 7 is now exact: all 100 random100 images and every fixture (4:4:4, 4:2:2,
4:4:0, 4:2:0, 4:1:1, grayscale, progressive, arithmetic, restart, odd sizes,
CMYK/YCCK) match a real ImageMagick 7 / libjpeg-turbo 2.1 sample for sample.
`internal/magick` checks this when ImageMagick is installed. The exception is
big-gamut YCC, which libjpeg-turbo does not implement.

Items 3 and 6 change the output of `--dct fast` and `--dct float`. The values
are now close to the accurate IDCT (max error 4 and 2 on the fixtures); before
they were not usable. Default (`--dct int`) output is unchanged: all 3406
golden cases that do not involve these paths kept their exact fingerprints.

## Known limitations

- The default profile follows libjpeg 9 (scaled chroma IDCT) and is therefore
  not pixel-identical to libjpeg-turbo based decoders such as ImageMagick or
  Poppler; use `CompatibilityLibjpegTurbo` (or its PDF-named twin
  `CompatibilityPopplerPDF`) when matching those matters. Both
  profiles are tested.
- The repository's `jpeg-9f/` copy is not the pristine IJG tree (some source
  files are trimmed, debug prints go to stdout, `.libs/` is not shipped), so it
  cannot be used as an oracle as-is. The fixtures were generated with an IJG
  `cjpeg` built from it and cross-checked with libjpeg-turbo through Pillow.
