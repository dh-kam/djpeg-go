# djpeg-go

`djpeg-go`는 Independent JPEG Group의 JPEG 소프트웨어 중 decompressor 경로를
Pure Go로 포팅한 프로젝트입니다. 라이브러리 목표는 libjpeg 호환 decompressor
API이고, `cmd/djpeg` 바이너리는 그 API 위에 얹힌 CLI 호환/디버그 도구입니다.
현재 기준 upstream은 2024년 1월 14일에 배포된 IJG libjpeg 9f입니다.

디코더는 Go로 구현되어 있으며 런타임에 libjpeg를 링크하지 않습니다. 로컬의
`jpeg-9f/` 트리는 parity와 성능 테스트를 위한 upstream 기준 구현으로
보관합니다.

## 현재 상태

- 모든 JPEG coding process(baseline, extended sequential, progressive)를
  Huffman/arithmetic entropy coding 모두에서 지원하며 테스트로 검증합니다
  (scanline, raw component, coefficient).
- CLI 출력 중 PPM/PGM 경로가 가장 많이 검증되어 있습니다.
- BMP, Targa, RLE, 제한적인 GIF writer 코드가 있지만 exact parity 측정은
  현재 PPM/PGM 출력 기준입니다.
- `CompatibilityLibjpegTurbo`(동작 동일: `CompatibilityPopplerPDF`)는 random100 및 fixture 코퍼스(모든 샘플링 레이아웃,
  progressive, arithmetic, restart interval)에서 libjpeg-turbo 2.1
  (ImageMagick 7)과 픽셀 단위로 일치합니다. [docs/known-issues.md](docs/known-issues.md) 참고.

API 등급, 버전 정책, 호환성 약속: [docs/stability.md](docs/stability.ko.md).

최신 측정 결과는 [docs/exact-100-result.md](docs/exact-100-result.md)와
[docs/performance.md](docs/performance.md)를 참고하세요.

## Upstream

이 프로젝트는 Independent JPEG Group의 작업을 일부 기반으로 합니다. Go
구현은 포팅에 필요한 범위에서 IJG의 자료 구조, marker parsing, entropy
decode, IDCT 동작, color conversion, 일부 `djpeg` 출력 동작을 기준으로
삼았습니다.

중요한 upstream 기준 파일:

- `jpeg-9f/README`: upstream IJG 라이선스와 문서
- `jpeg-9f/jd*.c`, `jpeg-9f/jidct*.c`, `jpeg-9f/jdsample.c`,
  `jpeg-9f/jdcolor.c`: 디코더 동작 기준
- `jpeg-9f/.libs/djpeg`: 포함되어 있지 않습니다. 번들된 `jpeg-9f/` 트리는 일부
  파일이 제거되고 디버그 출력이 있는 축약본이라 그대로는 빌드되지 않습니다.
  `scripts/exact100_compare.py` / `scripts/perf_compare.py`는 순정 IJG 9f
  `djpeg` 빌드 또는 설치된 `djpeg`가 필요합니다.

이 프로젝트는 Independent JPEG Group과 제휴되어 있지 않습니다.

## 빌드

```bash
make build
```

`GOBIN`에 CLI를 설치하려면:

```bash
go install ./cmd/djpeg
```

단일 release 타깃 빌드:

```bash
make linux-amd64-release VERSION=v0.1.0-202605.1-9f
```

전체 release 타깃 빌드:

```bash
make release VERSION=v0.1.0-202605.1-9f
```

릴리스 태그는 `vSEMVER-YYYYMM.seq-upstreamversion` 형식을 사용합니다.
예시는 `v0.1.0-202605.1-9f`입니다. 현재 월 기준 다음 태그를 출력하려면:

```bash
make bump-up SEMVER=0.1.0 UPSTREAM_VERSION=9f
```

## 빠른 사용법

Go 라이브러리로 사용:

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

정확한 byte layout이 필요하면 raw pixel raster를 사용할 수 있습니다.

```go
raster, err := libjpeg.DecodeRaster(
	input,
	libjpeg.WithCompatibility(libjpeg.CompatibilityPopplerPDF),
)
if err != nil {
	return err
}
// raster.Pix는 top-down Gray8 또는 RGB24 데이터이며 row당 raster.Stride byte입니다.
```

현재 import path는 repository 이름을 따릅니다. 예제에서 root package를 `libjpeg`로
alias하는 이유는 공개 API의 주 대상이 Poppler/go-pdf 연동면이기 때문입니다.
`djpeg` parity는 회귀 테스트와 CLI frontend로 유지합니다.

JPEG를 raw binary PPM/PGM으로 디코딩:

```bash
./dist/djpeg-linux-amd64-debug --ppm input.jpg > output.ppm
```

fancy upsampling 비활성화:

```bash
./dist/djpeg-linux-amd64-debug --dct int --nosmooth --ppm input.jpg > output.ppm
```

PDF 4:2:0 DCT stream에서 Poppler/ImageMagick 방식 출력과 맞추기:

```bash
./dist/djpeg-linux-amd64-debug --compatibility libjpeg-turbo --ppm input.jpg > output.ppm
```

기존 `--turbo-fancy` 플래그는 이 compatibility profile의 deprecated alias로
유지합니다.

파일로 출력:

```bash
./dist/djpeg-linux-amd64-debug --ppm --outfile output.ppm input.jpg
```

더 많은 예시는 [docs/examples.ko.md](docs/examples.ko.md)에 있습니다. 공개 Go
라이브러리 facade는 [docs/library-api.ko.md](docs/library-api.ko.md)에 자세히
정리되어 있습니다.

## 백엔드 팩토리 (`codec`) — 권장 SDK 진입점

`codec` 하위 패키지는 순수 Go 디코더와 Go 표준 `image/jpeg`를 하나의 `codec.Decoder`
인터페이스로 묶습니다. 백엔드를 하나만 지정하면 해당 구현을 그대로 반환하고, 여러 개를
지정하면 순서대로 시도하는 폴백 체인이 됩니다(입력은 한 번만 읽어 버퍼링한 뒤 각 백엔드에
다시 제공합니다). 공개 API는 모두 순수 Go이며 외부 프로세스를 실행하지 않습니다.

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

두 백엔드 모두 Gray8, RGB24, CMYK32 래스터를 반환합니다. CMYK32 샘플은 libjpeg의 원본
극성(Adobe 파일은 반전된 CMYK, 0 = 잉크 최대)을 유지하며, `DecodeConfig`는 Adobe/컴포넌트
메타데이터를 일관되게 보고합니다. `BackendStdlib`은 지원할 수 없는 옵션(스케일링, 양자화,
raw 출력 등)에 `djpeg.ErrUnsupported`를 반환하므로 폴백 체인은 다음 백엔드로 넘어갑니다.

### ImageMagick (내부 전용, 렌더링 일치성 검증용)

`internal/magick`은 ImageMagick CLI(`convert`/`magick`)를 참조 디코더로 감싼 패키지이며, 이
저장소의 테스트에서 Go 디코더와의 렌더링 일치성을 판단할 때만 사용합니다. `internal`
패키지라 다른 모듈에서 import할 수 없고, `codec`은 이를 import하지도, 백엔드나 `Config`
필드로 노출하지도 않습니다.

```bash
go test ./internal/magick -run 'TestRenderingParity|TestRealMagick' -v
```

ImageMagick이 없으면 테스트는 skip됩니다(`DJPEG_MAGICK_BINARY`로 바이너리 지정 가능). 일치성은
ImageMagick/Poppler 출력에 맞추기 위한 `CompatibilityLibjpegTurbo` 프로파일 기준으로 측정합니다.

## 검증

Go 테스트 실행:

```bash
make test
make vet
```

`go test ./...`에는 behavior-golden 스위트(`tests/behavior_golden_test.go`, 약
3,500개 고정 케이스), cross-encoding correctness 테스트, 아키텍처 규칙 테스트
(`internal/archtest`)가 포함됩니다. 의도한 동작 변경 후에는
`go test ./tests -run 'TestBehaviorGolden$' -update-golden`으로 재기록하고
diff를 검토하세요.

ImageMagick parity 테스트 (ImageMagick이 없으면 skip):

```bash
go test ./internal/magick -run 'TestRenderingParity|TestRealMagick'
```

IJG 9f C 기준 구현과 exact parity 확인 (순정 로컬 빌드 또는 설치된 `djpeg` 필요,
Upstream 참고):

```bash
go build -o /tmp/djpeg_go_exact100 ./cmd/djpeg
scripts/exact100_compare.py \
  --mode both \
  --go-djpeg /tmp/djpeg_go_exact100 \
  --quiet-ok
```

C와 Go 성능 비교 (동일한 C 기준 필요. [docs/performance.md](docs/performance.md)에는
`go test -bench`로 측정한 Go 단독 수치가 있습니다):

```bash
go build -o /tmp/djpeg_go_perf ./cmd/djpeg
scripts/perf_compare.py \
  --go-djpeg /tmp/djpeg_go_perf \
  --mode both \
  --warmup 1 \
  --repeat 5
```

## 저장소 구조

- package root (`github.com/dh-kam/djpeg-go`): 공개 Go 라이브러리 API
- `codec`: SDK facade (백엔드 팩토리, 폴백 체인, context와 크기 제한)
- `cmd/djpeg`: `djpeg` 워크플로와 맞춘 CLI
- `internal/djpegcli`: CLI용 Cobra/Viper command orchestration
- `internal/decoder`: 디코딩 세션 (use-case 계층)
- `internal/domain`: 공유 어휘(color space, table, 상수, zigzag)
- `internal/marker`: marker parsing과 decompressor metadata
- `internal/entropy`: Huffman(sequential/progressive)과 arithmetic 디코딩
- `internal/idct`: inverse DCT 구현과 블록별 dispatcher
- `internal/colorconv`: color conversion lookup table
- `internal/render`: upsampling 및 output row로의 color conversion
- `internal/output`: PPM/PGM, BMP, GIF, Targa, RLE writer
- `internal/archtest`: 계층 간 의존 규칙 검증
- `internal/magick`: parity 테스트 전용 ImageMagick 참조 디코더
- `tests`: 통합, CLI, parity, golden 동작, benchmark 테스트와 공용 fixture
- `scripts`: parity 및 성능 측정 하네스, fixture 생성기
- `docs`: [아키텍처](docs/architecture.md), [안정성](docs/stability.ko.md), [known-issues](docs/known-issues.md), [library-api](docs/library-api.ko.md), [examples](docs/examples.ko.md), [성능](docs/performance.md), [exact-100-result](docs/exact-100-result.md) (과거 기록)
- `jpeg-9f`: upstream IJG 기준 소스와 로컬 C reference build

## CI와 Release

GitHub Actions는 push와 pull request마다 gofmt 검사, `make vet`, `make test`,
command build, `-race` job을 실행합니다. 수동 Release workflow(*Actions >
Release*, `main`에서 실행)는 vet/test/race를 다시 돌리고, 다음 bump-up 태그를
계산하고, Linux/macOS/Windows amd64/arm64 정적 release 바이너리를 빌드하고,
`SHA256SUMS`를 만들고, git tag를 생성한 뒤 자동 생성 노트와 함께 GitHub
Release를 게시하며 Go module proxy를 미리 데워 `go get ...@<tag>`가 바로
동작하게 합니다.

## 라이선스

이 저장소의 원본 Go 코드는 MIT License로 배포합니다. [LICENSE](LICENSE)를
참고하세요.

일부 코드는 Independent JPEG Group의 소프트웨어에서 파생되었거나 이를
기반으로 하며, 해당 부분에는 IJG 라이선스 조건이 함께 적용됩니다. 특히 이
소프트웨어는 Independent JPEG Group의 작업을 일부 기반으로 합니다.
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)와 `jpeg-9f/README`를
참고하세요.
