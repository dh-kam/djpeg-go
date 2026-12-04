# Architecture

djpeg-go is layered so that dependencies point inward: facades call the
use-case layer, which drives stage adapters, which share one vocabulary
package. `internal/archtest` fails the build when an import points the wrong
way or a new package is not classified.

```mermaid
flowchart TD
  subgraph facades [Facades]
    codec["codec"]
    root["djpeg (root)"]
    cli["internal/djpegcli, cmd/djpeg"]
    portable["internal/portable"]
  end
  subgraph usecase [Use case]
    decoder["internal/decoder"]
  end
  subgraph adapters [Stage adapters]
    marker["internal/marker"]
    entropy["internal/entropy"]
    idct["internal/idct"]
    render["internal/render"]
    colorconv["internal/colorconv"]
    output["internal/output"]
  end
  domain["internal/domain"]

  codec --> root
  codec --> portable
  portable --> root
  cli --> root
  cli --> output
  root --> decoder
  root --> marker
  root --> output
  root --> domain
  decoder --> marker
  decoder --> entropy
  decoder --> idct
  decoder --> render
  decoder --> colorconv
  render --> colorconv
  marker --> domain
  entropy --> domain
  idct --> domain
  render --> domain
  colorconv --> domain
  decoder --> domain
```

## Layers

| Layer | Packages | Responsibility |
|---|---|---|
| Domain | `internal/domain` | Vocabulary shared by all stages: format limits, `ColorSpace`, `ColorTransform`, `IDCTMethod`, quantization/Huffman table values, zigzag tables, `Block`/`BlockRow` sample types. Imports nothing from the module and no I/O packages. |
| Stage adapters | `marker`, `entropy`, `idct`, `colorconv`, `render`, `output` | One decoding stage each, depending only on the domain (and `render` on `colorconv`). They know nothing about sessions or each other. |
| Use case | `internal/decoder` | A decompression session: consumes the header, chooses and wires the stages for the parsed frame, serves scanlines, raw component rows or coefficients. |
| Facades | root `djpeg`, `codec`, `internal/djpegcli`, `internal/portable` | The public SDK (root and `codec`), the command line and the helpers backing `codec`'s stdlib backend. |

`internal/magick` (ImageMagick reference decoder) and `internal/testutil` are
test-only support and are not part of the production graph.

## Stages of a decode

| Stage | Package | Notes |
|---|---|---|
| Marker parsing, table and frame state | `marker` | Fills the libjpeg-style decompressor state (components, tables, scan parameters, Adobe/JFIF info). |
| Entropy decoding | `entropy` | Sequential and progressive Huffman, arithmetic coding. Produces coefficient blocks in natural order. |
| Dequantization + inverse DCT | `idct` | `Dispatcher` owns the multiplier tables and picks ISLOW, IFAST, float or a scaled IDCT per block, in one place for sequential and progressive paths. |
| Upsampling + color conversion | `render` | Turns component planes into output rows (replication, fancy 2x filter, YCC/RGB/CMYK/gray conversions) using `colorconv` tables. |
| Output formats | `output` | PPM/PGM, BMP, GIF, Targa, RLE writers and color quantization (CLI). |

`internal/decoder` is split by stage: `options.go` (session parameters),
`startup.go` (header and stage selection), `scandata.go` (entropy segment and
restart markers), `mcu.go` (MCU rows), `coefficients.go` (progressive and
coefficient output), `reconstruct.go` (blocks to planes), `scanlines.go`
(rendering and teardown), `rawdata.go`, `accessors.go`, `types.go`.

## SOLID in this code base

| Principle | How it shows up | Where it is enforced or proven |
|---|---|---|
| Single responsibility | One stage per package (`marker`, `entropy`, `idct`, `render`, `colorconv`, `output`). The session is split by concern: `scandata.go` (segment extraction), `budget.go` (`memoryBudget`), `options.go` (typed `override[T]`), `reconstruct.go`, `scanlines.go`. Color-space rules (`ChromaNeeded`, `ConversionSupported`, `DefaultOutputColorSpace`) live in `domain`, not in the session. `render` picks its row conversion once (`selectConverter`) instead of branching per row. | `internal/render`, `internal/domain`, `internal/decoder/budget_test.go` |
| Open/closed | New entropy coders, IDCTs or renderers are added by implementing a port and selecting it in the stage factory. `output.Register` adds a writer format; `codec`'s `backendFactories` table adds a backend. Neither factory function changes. | `internal/decoder/stages_test.go` swaps the transform, entropy and render stages; `output` registry test |
| Liskov substitution | All entropy decoders (sequential/progressive Huffman, arithmetic) satisfy one `mcuDecoder` contract (`Start`, `DecodeMCU`) and are interchangeable inside a scan loop; every `blockTransformer` method produces the same sample layout. | golden test over every coding process; `stages_test.go` |
| Interface segregation | The session's ports have one or two methods each (`mcuDecoder`, `blockTransformer`, `rowRenderer`). The public `Decoder` talks to its session through eight role interfaces (`headerEngine`, `scanlineEngine`, `rawEngine`, ...), composed into `engine`. `codec.Decoder` stays small. | `engine.go`, `engine_internal_test.go` |
| Dependency inversion | `internal/decoder` defines the ports (`ports.go`) and depends on them; only the `stage_*.go` files import the adapter packages and the public `Decoder` receives its session through the `engine` interface (`newEngine`). | `archtest.TestSessionCoreDependsOnPortsNotAdapters` |

Known limit: the session still reads the parser's `marker.Decompressor`, a
libjpeg-style shared state record, directly. Hiding it behind a frame
interface would mean splitting parser state from decoding parameters across
roughly 150 access sites; it is the next step if the parser ever needs to be
replaceable.

## Verification strategy

| Test | What it protects |
|---|---|
| `tests/behavior_golden_test.go` | ~3400 recorded behaviors through public entry points (library, CLI, `codec`): the safety net for any internal change. |
| `tests/correctness_test.go` | Properties that must hold regardless of the golden file: all encodings of an image decode identically, libjpeg-turbo reference hashes, IDCT tolerances, BG-YCC formula. |
| `internal/archtest` | The dependency rule above. |
| Per-package unit tests | Entropy decoders, IDCTs and dispatcher, color tables, renderer, marker parsing, output writers. |
| `tests/sdk_smoke_test.go` | The module consumed from another module (internal packages unreachable, `codec` has no ImageMagick backend). |

Rules for changing internals: run `go test ./...`; any change in
`TestBehaviorGolden` must be explained and only then re-recorded with
`-update-golden` (see [tests/README.md](../tests/README.md)).
