# API Stability and Versioning

This document states what SDK users can rely on. It is a policy for a
pre-1.0 module: the tiers below say how carefully each part is kept
compatible, not that nothing will ever change.

## Versions

- `djpeg.Version()` returns the library version: the link-time value if set,
  otherwise the module version from the Go build info when used as a
  dependency, otherwise `devel`.
- `djpeg.UpstreamVersion` is the IJG libjpeg release being tracked (`9f`).
- Release tags are `vSEMVER-YYYYMM.seq-UPSTREAM` (for example
  `v0.1.0-202605.1-9f`; see the README). They are Go pre-release style
  versions, so pin an explicit version in `go.mod` instead of relying on
  `@latest`.
- The minimum Go version is the `go` directive in `go.mod`.

## Tiers

### Tier 1 - stable surface

Changes here are avoided; when unavoidable they are announced in release notes
and the old form is kept as a deprecated alias for at least one release.

- Package `codec`: `NewDecoder`, `Config` (fields `Backends`, `Options`,
  `MaxInputBytes`), `Backend` and its constants, `Decoder`, `Result`,
  `ConfigResult`, `ErrInvalidConfig`, `ErrInputTooLarge`.
- Root package one-shot decoding: `Decode`, `DecodeConfig`, `DecodeRaster`,
  `DecodeRasterConfig` and their `...WithOptions` forms.
- Data types: `Raster`, `NewRaster`, `PixelFormat`, `ColorSpace`, `Config`.
- Options: `Option`, `Options` and the `With...` constructors.
- Errors: `ErrInvalidJPEG`, `ErrUnsupported`, `ErrInvalidOption`,
  `ErrMemoryLimit` (match with `errors.Is`).
- `Version`, `UpstreamVersion`, `ModulePath`.

`codec.Decoder` is an interface meant to be called, not implemented by users.
New methods may be added in a minor release (the `...Context` methods were
added this way before the first release); callers are unaffected.

### Tier 2 - advanced, libjpeg-compatible

The root package's low-level `Decoder` (scanline reading, buffered-image
passes, coefficient and raw component output, mutable decoder parameters,
saved markers and marker processors, quantization and Huffman table access).
These follow libjpeg semantics. Behavior is stable, but signatures may change
in a minor release before 1.0; changes are listed in the release notes.

### Tier 3 - no compatibility promise

- Everything under `internal/` (unreachable from other modules).
- The `cmd/djpeg` command line: flags and output formats other than PPM/PGM are
  a parity and debugging tool, not an API.
- The ImageMagick based reference decoder, which exists only for this
  repository's own parity tests and is not exposed anywhere.

## Behavior guarantees

- **Default decoding** targets pixel-exact parity with IJG 9f
  (`djpeg -dct int`), measured on `tests/testdata/random100`
  (see [exact-100-result.md](exact-100-result.md)). A change to default output
  is treated as a breaking change.
- **`CompatibilityLibjpegTurbo`** is a pure libjpeg-turbo 2.x emulation (pixel-exact
  with ImageMagick 7 / libjpeg-turbo 2.1 on the random100 and fixture corpora,
  except big-gamut YCC, which libjpeg-turbo lacks). Its output is pinned by the
  behavior golden test.
- **`CompatibilityPopplerPDF`** currently behaves identically and targets Poppler/ImageMagick style PDF DCT
  output and is pixel-exact with libjpeg-turbo 2.1 (ImageMagick 7) on the
  random100 corpus and the fixture corpus, except for big-gamut YCC, which
  libjpeg-turbo lacks. Further refinements to match those decoders are called
  out in release notes.
- **Output layout** from `codec` is Gray8, RGB24 or CMYK32 regardless of
  backend. CMYK samples keep libjpeg raw polarity (Adobe files store inverted
  CMYK, 0 = full ink).
- `BackendStdlib` decodes through `image/jpeg`. Chroma upsampling and rounding
  differ from the IJG-exact path, so its pixels are close to, not identical
  with, the `djpeg` backend. Use `BackendDjpeg` first when exact output
  matters.
- **Concurrency**: `codec.Decoder` and the one-shot root functions are safe to
  call concurrently. A root `Decoder` value is not safe for concurrent use.

## Deprecation

Deprecated identifiers (currently `WithTurboFancy` and
`CompatibilityTurboFancy`, replaced by `CompatibilityPopplerPDF`) carry a
`Deprecated:` comment and stay for at least one release before removal.
