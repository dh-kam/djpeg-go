# djpeg-go

[English](README.md) | [한국어](README.ko.md)

`djpeg-go`는 Independent JPEG Group의 JPEG 소프트웨어 중 decompressor 경로를
Pure Go로 포팅한 프로젝트입니다. 라이브러리 목표는 libjpeg 호환 decompressor
API이고, `cmd/djpeg` 바이너리는 그 API 위에 얹힌 CLI 호환/디버그 도구입니다.
현재 기준 upstream은 2024년 1월 14일에 배포된 IJG libjpeg 9f입니다.

디코더는 CGo 없이 순수 Go로 구현되어 있으며 런타임에 libjpeg를 링크하지
않습니다. 로컬의 `jpeg-9f/` 트리는 parity와 과거 비교를 위한 upstream 기준
소스로 보관합니다.

## 현재 상태

- **전체 JPEG coding process 지원 (behavior fixture 32/32)**: baseline,
  extended sequential, progressive 모드를 Huffman 및 arithmetic entropy
  coding 모두에서 지원하며, restart interval, 모든 주요 샘플링 레이아웃
  (4:4:4, 4:2:2, 4:4:0, 4:2:0, 4:1:1), grayscale, RGB, CMYK/YCCK, big-gamut
  YCC/RGB(`LSE` / subtract-green)와 scanline·raw component·DCT 계수 출력을
  제공합니다.
- **정확한 렌더링 일치성**:
  - `CompatibilityLibjpegTurbo`(별칭: `CompatibilityPopplerPDF`)는
    `random100` 코퍼스, GeoTopo PDF 픽스처, IJG 참조 장미 사진, behavior
    픽스처 코퍼스(단, `libjpeg-turbo`가 미지원하는 big-gamut YCC 제외)에서
    `libjpeg-turbo 2.1.5`(Poppler / ImageMagick 7 / Pillow)와 **픽셀 단위
    100.00% 일치(diff 픽셀 0개)**합니다. [docs/known-issues.md](docs/known-issues.md) 참고.
  - 기본 모드는 `tests/testdata/random100`에서 IJG 9f `djpeg -dct int`와
    기본 smooth 및 `--nosmooth` 모두 **Exact-100 일치**를 달성했습니다.
- **신뢰할 수 없는 입력 대비 하드닝**:
  - 저장 마커, 스캔 세그먼트, iMCU 스트리밍 링 버퍼, 렌더러 스크래치 버퍼,
    계수 배열, 양자화기, `codec` 입력 버퍼링, CLI 출력 writer 전반에 통합
    `MaxMemoryBytes` 예산 적용.
  - 마커 파싱, 엔트로피 디코딩, restart 재동기화, 복원, 렌더링, `codec`
    변환 루프 전체에 협력적 `context.Context` 취소 전파.
  - DHT/DQT 원자적 스테이징 커밋, 조기 마커 충돌 시 `insufficient_data`
    래치(Huffman CPU 증폭 차단), `0xFF` 패딩 상한, `umask`/심볼릭 링크를
    안전하게 처리하는 원자적 CLI 파일 쓰기, 퍼징 검증.
- **CLI 출력**: PPM/PGM 경로가 가장 철저히 검증되어 있으며 BMP, OS/2 BMP,
  Targa, RLE, GIF/GIF0 writer도 포함되어 있습니다.

API 등급, 버전 정책, 호환성 약속: [docs/stability.ko.md](docs/stability.ko.md).

## 성능 및 라이브러리 비교

**2026-12-27** 측정, Linux x86-64, Intel Core i7-12700K (P/E-코어 스케줄링
편차 제거를 위해 `taskset -c 0` 단일 P-코어 고정), Go 1.25.7, 이미지당 단일
스레드 디코딩 기준입니다(Go: `go test -bench -benchmem`으로 `benchtime=5x`
3회 중앙값, Pillow: 인메모리 배치 15–25회 중앙값, CLI: 워밍업 후 전체 코퍼스
5회 중앙값). 상세 방법론과 최적화 이력은 [docs/performance.md](docs/performance.md)를
참고하세요.

### 1. 고엔트로피 코퍼스 (`tests/testdata/random100/*.jpg`)

baseline JPEG 100장, 압축 입력 20.02 MB, 출력 픽셀 **21,262,941**개.

| 라이브러리 / 모드 | 런타임 | 출력 | 중앙값 시간 | 처리량 | `djpeg-go` 기본 대비 | Heap Alloc / op | Allocs / op |
|---|---|---|---:|---:|---:|---:|---:|
| Pillow 12.1.1 (`libjpeg-turbo 2.1.5`) | Native C + SIMD | RGB24 | 158.0 ms | 134.6 MP/s | 1.48× 빠름 | — (C heap) | — |
| `djpeg-go` (`DecodeRaster` + `WithFast`) | Pure Go | RGB24 | 196.8 ms | 108.0 MP/s | 1.19× 빠름 | 67.4 MB | 2,338 |
| `djpeg-go` (`DecodeRaster` + `WithNoSmooth`) | Pure Go | RGB24 | 205.7 ms | 103.4 MP/s | 1.14× 빠름 | 67.3 MB | 2,238 |
| `djpeg-go` (`DecodeRaster`, `CompatibilityLibjpegTurbo`) | Pure Go | RGB24 | 221.8 ms | 95.9 MP/s | 1.06× 빠름 | 67.3 MB | 2,238 |
| `djpeg-go` (스트리밍 `ReadScanlines`, 기본) | Pure Go | RGB24 행 | 225.9 ms | 94.1 MP/s | 1.04× 빠름 | **3.15 MB** | **2,011** |
| **`djpeg-go` (`DecodeRaster`, 기본 IJG 9f)** | **Pure Go** | **RGB24** | **234.1 ms** | **90.8 MP/s** | **1.00×** | **67.3 MB** | **2,241** |
| `gen2brain/jpegli` v0.4.2 | Go + WASM (`wazero`) | `*image.YCbCr` | 408.4 ms | 52.1 MP/s | 1.74× 느림 | 331.8 MB | 50,460 |
| Go 표준 `image/jpeg` (`jpeg.Decode` 원본) | Pure Go | `*image.YCbCr` | 479.0 ms | 44.4 MP/s | 2.05× 느림 | 42.5 MB | 540 |
| Go 표준 `image/jpeg` → RGB24 (`codec.BackendStdlib`) | Pure Go | RGB24 | 596.8 ms | 35.6 MP/s | 2.55× 느림 | 151.9 MB | 3,522 |

> `random100` 기준 순수 Go `djpeg-go`는 RGB 변환을 생략한 Go 표준 `image/jpeg`
> 보다도 **2.05× 빠르며**, 동일한 RGB24 출력 기준으로는 **2.55× 빠르고 힙
> 할당을 2.3× 절감**(스트리밍 스캔라인 모드에서는 **48× 절감**, 3.15 MB)합니다.
> `gen2brain/jpegli`(WASM) 대비 **1.74× 빠르고 힙 할당은 4.9× 적으며**,
> 네이티브 C+SIMD `libjpeg-turbo`와도 **`CompatibilityLibjpegTurbo` 기준
> 1.40×**(기본 1.48×) 격차 이내입니다.

### 2. 사진 및 PDF 다이어그램 코퍼스 (GeoTopo + IJG Rose, ×50)

일반적인 압축률의 실제 이미지 100회 디코딩(GeoTopo 359×372 PDF 다이어그램 +
IJG Rose 227×149 사진 × 50회), 출력 픽셀 **8,368,550**개.

| 라이브러리 / 모드 | 런타임 | 출력 | 중앙값 시간 | 처리량 | Heap Alloc / op | Allocs / op |
|---|---|---|---:|---:|---:|---:|
| Pillow 12.1.1 (`libjpeg-turbo 2.1.5`) | Native C + SIMD | RGB24 | 17.4 ms | 481.0 MP/s | — (C heap) | — |
| `djpeg-go` (`DecodeRaster` + `WithFast`) | Pure Go | RGB24 | 33.8 ms | 247.3 MP/s | 27.2 MB | 2,320 |
| `djpeg-go` (`DecodeRaster` + `WithNoSmooth`) | Pure Go | RGB24 | 34.6 ms | 241.7 MP/s | 27.1 MB | 2,220 |
| **`djpeg-go` (`DecodeRaster`, 기본 IJG 9f)** | **Pure Go** | **RGB24** | **42.1 ms** | **198.9 MP/s** | **27.1 MB** | **2,216** |
| `djpeg-go` (`DecodeRaster`, `CompatibilityLibjpegTurbo`) | Pure Go | RGB24 | 42.9 ms | 195.1 MP/s | 27.1 MB | 2,220 |
| Go 표준 `image/jpeg` (`jpeg.Decode` 원본) | Pure Go | `*image.YCbCr` | 56.3 ms | 148.6 MP/s | 15.3 MB | 600 |
| `gen2brain/jpegli` v0.4.2 | Go + WASM (`wazero`) | `*image.YCbCr` | 74.0 ms | 113.0 MP/s | 135.1 MB | 49,820 |
| Go 표준 `image/jpeg` → RGB24 (`codec.BackendStdlib`) | Pure Go | RGB24 | 101.7 ms | 82.3 MP/s | 43.3 MB | 2,900 |

### 3. Progressive JPEG 코퍼스 (사진 20장, 3.45 MB, 3.77M px)

`random100` 상위 20장을 다중 스캔 progressive JPEG(`-interlace Plane
-quality 85`)으로 변환한 코퍼스, 출력 픽셀 **3,767,280**개.

| 라이브러리 / 모드 | 런타임 | 출력 | 중앙값 시간 | 처리량 | Heap Alloc / op | Allocs / op |
|---|---|---|---:|---:|---:|---:|
| Pillow 12.1.1 (`libjpeg-turbo 2.1.5`) | Native C + SIMD | RGB24 | 84.0 ms | 44.8 MP/s | — (C heap) | — |
| `djpeg-go` (`DecodeRaster`, `CompatibilityLibjpegTurbo`) | Pure Go | RGB24 | 120.6 ms | 31.2 MP/s | 36.6 MB | 1,080 |
| **`djpeg-go` (`DecodeRaster`, 기본 IJG 9f)** | **Pure Go** | **RGB24** | **122.4 ms** | **30.8 MP/s** | **40.4 MB** | **1,086** |
| Go 표준 `image/jpeg` (`jpeg.Decode` 원본) | Pure Go | `*image.YCbCr` | 157.0 ms | 24.0 MP/s | 40.4 MB | 256 |
| Go 표준 `image/jpeg` → RGB24 (`codec.BackendStdlib`) | Pure Go | RGB24 | 178.4 ms | 21.1 MP/s | 59.5 MB | 849 |

### 4. CLI 배치 처리량 및 기능 지원 범위

- **CLI 배치 (`random100`, 프로세스 100회 실행 → PPM)**: `djpeg-go`는
  **329.7 ms**(`--fast`), **338.1 ms**(`--nosmooth`), **353.4 ms**
  (`--compatibility libjpeg-turbo`), **369.0 ms**(기본)로 ImageMagick
  7.1.2-18(`magick <in> ppm:-`, **432.0 ms**) 대비 프로세스 기동 오버헤드가
  작아 파일당 CLI 실행 기준 **1.17×–1.31× 빠릅니다**.
- **포맷/코딩 프로세스 지원 범위 (`tests/testdata/behavior/*.jpg`, 32개 픽스처)**:

| 라이브러리 | 성공 수 | Arithmetic (7) | Progressive + DRI | `libjpeg-turbo` 4:2:0 완전 일치 | IJG 9 LSE / BG-YCC | Zero CGo |
|---|---:|:---:|:---:|:---:|:---:|:---:|
| **`djpeg-go`** | **32 / 32** | 지원 | 지원 | **지원** (`CompatibilityLibjpegTurbo`) | **지원** | **지원** |
| Pillow 12.1.1 / ImageMagick 7.1.2 (`libjpeg-turbo 2.1.5`) | 31 / 32 | 지원 | 지원 | 기준 구현 | 미지원 (`0xF8` LSE 실패) | 미지원 (C) |
| `gen2brain/jpegli` v0.4.2 | 24 / 32 | 미지원 (WASM trap) | 미지원 | 미지원 (`*image.YCbCr`) | 미지원 (건너뜀) | 지원 (WASM) |
| Go 표준 `image/jpeg` (Go 1.25.7) | 23 / 32 | 미지원 | 미지원 | 미지원 (`*image.YCbCr`) | 미지원 | 지원 |

## 결과물 및 픽셀 Diff 비교

**`libjpeg-turbo 2.1.5`** 기준 출력(Poppler `pdfimages`, Pillow 12.1.1,
ImageMagick 7.1.2-18과 바이트 단위 동일)과의 시각적 비교입니다. 하단 행은
픽셀별 최대 채널 오차를 **10배 증폭**한 히트맵(`max(|ΔR|, |ΔG|, |ΔB|) × 10`)이며,
완전한 검은색(`Δ = 0`)이 비트 단위 일치 픽셀을 의미합니다.

### GeoTopo PDF 다이어그램 (`359×372`, 4:2:0 Baseline)

![GeoTopo PDF 다이어그램 출력 및 픽셀 diff 비교](docs/images/diff-geotopo-p76.png)

### IJG 참조 장미 사진 (`227×149`, 4:2:0 Baseline)

![IJG 참조 장미 사진 출력 및 픽셀 diff 비교](docs/images/diff-ijg-rose.png)

| 디코더 | GeoTopo 완전 일치 픽셀 | GeoTopo `max \|Δ\|` / MAE / PSNR | Rose 완전 일치 픽셀 | Rose `max \|Δ\|` / MAE / PSNR |
|---|---:|---:|---:|---:|
| **`djpeg-go` (`CompatibilityLibjpegTurbo`)** | **133,548 / 133,548 (100.00%)** | **0 / 0.0000 / ∞** | **33,823 / 33,823 (100.00%)** | **0 / 0.0000 / ∞** |
| `djpeg-go` (기본 / IJG 9f scaled chroma IDCT) | 83,613 / 133,548 (62.61%) | 108 / 1.0066 / 37.40 dB | 14,939 / 33,823 (44.17%) | 28 / 0.7442 / 43.91 dB |
| `djpeg-go` (`--nosmooth`, box upsampling) | 81,453 / 133,548 (60.99%) | 114 / 1.3412 / 35.23 dB | 10,944 / 33,823 (32.36%) | 34 / 1.2762 / 39.88 dB |
| Go 표준 `image/jpeg` (Go 1.25.7) | 65,873 / 133,548 (49.33%) | 113 / 1.3971 / 35.23 dB | 6,073 / 33,823 (17.96%) | 34 / 1.3635 / 39.81 dB |
| `gen2brain/jpegli` v0.4.2 (WASM → `*image.YCbCr`) | 15,013 / 133,548 (11.24%) | 118 / 2.0355 / 34.48 dB | 5,353 / 33,823 (15.83%) | 34 / 1.4988 / 39.34 dB |

> 차이가 발생하는 이유: `CompatibilityLibjpegTurbo`는 `libjpeg-turbo`의 8×8
> 정수 IDCT, triangle fancy 4:2:0/4:2:2/4:4:0 크로마 필터, 고정소수점 YCbCr→RGB
> 테이블을 비트 단위로 재현합니다. 기본 `djpeg-go`는 IJG 9f의 16×16 scaled
> chroma IDCT를 따릅니다(IJG 9f `djpeg`와 Exact-100 일치). Go 표준 `image/jpeg`와
> `gen2brain/jpegli`는 `*image.YCbCr`(`SubsampleRatio420`)을 반환하므로 RGB
> 변환 시 최근접 크로마 업샘플링과 Go `color.YCbCrToRGB`를 거치게 됩니다.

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
make linux-amd64-release VERSION=v0.11.1-202612.1-9f
```

전체 release 타깃 빌드:

```bash
make release VERSION=v0.11.1-202612.1-9f
```

릴리스 태그는 `vSEMVER-YYYYMM.seq-upstreamversion` 형식을 사용합니다.
예시는 `v0.11.1-202612.1-9f`입니다. 현재 월 기준 다음 태그를 출력하려면:

```bash
make bump-up SEMVER=0.11.1 UPSTREAM_VERSION=9f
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

정확한 바이트 레이아웃, 컨텍스트 취소, 메모리 상한이 필요하면 raw pixel
raster API를 사용합니다.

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
// raster.Pix는 top-down Gray8, RGB24 또는 CMYK32 데이터이며 row당 raster.Stride byte입니다.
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

파일로 출력(`umask` 준수 및 기존 파일 권한을 보존하는 원자적 임시 파일 스테이징):

```bash
./dist/djpeg-linux-amd64-debug --ppm --outfile output.ppm input.jpg
```

더 많은 예시는 [docs/examples.ko.md](docs/examples.ko.md)에 있습니다. 공개 Go
라이브러리 facade는 [docs/library-api.ko.md](docs/library-api.ko.md)에 자세히
정리되어 있습니다.

## 백엔드 팩토리 (`codec`) — 권장 SDK 진입점

`codec` 하위 패키지는 순수 Go 디코더와 Go 표준 `image/jpeg`를 하나의 `codec.Decoder`
인터페이스로 묶습니다. 백엔드를 하나만 지정하면 해당 구현을 그대로 반환하고, 여러 개를
지정하면 순서대로 시도하는 폴백 체인이 됩니다(입력은 한 번만 읽어 버퍼링하며
`MaxMemoryBytes` 예산에서 차감한 뒤 각 백엔드에 다시 제공합니다). 공개 API는
모두 순수 Go이며 외부 프로세스를 실행하지 않습니다.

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
극성(Adobe 파일은 반전된 CMYK, 0 = 잉크 최대)을 유지하며, `DecodeConfig`는 SOS까지만
스트리밍 파싱하고 Adobe/컴포넌트 메타데이터를 일관되게 보고합니다. `BackendStdlib`은
지원할 수 없는 옵션(스케일링, 양자화, raw 출력 등)에 `djpeg.ErrUnsupported`를 반환하므로
폴백 체인은 다음 백엔드로 넘어갑니다.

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

Go 테스트, vet, race detector 실행:

```bash
make vet
make test
go test -race -count=1 ./...
```

`go test ./...`에는 behavior-golden 스위트(`tests/behavior_golden_test.go`, 약
3,500개 고정 케이스), cross-encoding correctness 테스트, 전 패키지 보안/견고성
하드닝 회귀 테스트, 아키텍처 규칙 테스트(`internal/archtest`)가 포함됩니다.
의도한 동작 변경 후에는
`go test ./tests -run 'TestBehaviorGolden$' -update-golden`으로 재기록하고
diff를 검토하세요.

공개 API 퍼저 실행:

```bash
go test -fuzz=^FuzzDecodeRasterPublicAPI$ -fuzztime=30s .
```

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
최신 Go 및 타 라이브러리 비교 벤치마크 수치가 있습니다):

```bash
scripts/benchmark.sh --mode both --warmup 1 --repeat 5
```

## 저장소 구조

- package root (`github.com/dh-kam/djpeg-go`): 공개 Go 라이브러리 API
- `codec`: SDK facade (백엔드 팩토리, 폴백 체인, context와 크기 제한)
- `cmd/djpeg`: `djpeg` 워크플로와 맞춘 CLI
- `internal/djpegcli`: CLI용 Cobra command orchestration
- `internal/decoder`: 디코딩 세션 (use-case 계층)
- `internal/domain`: 공유 어휘(color space, table, 상수, zigzag)
- `internal/marker`: marker parsing과 decompressor metadata
- `internal/entropy`: Huffman(sequential/progressive)과 arithmetic 디코딩
- `internal/idct`: inverse DCT 구현과 블록별 dispatcher
- `internal/colorconv`: color conversion lookup table
- `internal/render`: upsampling 및 output row로의 color conversion
- `internal/output`: PPM/PGM, BMP, GIF, Targa, RLE writer
- `internal/portable`: `codec`용 헤더 스캐너 및 래스터 변환 헬퍼
- `internal/archtest`: 계층 간 의존 규칙 검증
- `internal/magick`: parity 테스트 전용 ImageMagick 참조 디코더
- `tests`: 통합, CLI, parity, golden 동작, benchmark 테스트와 공용 fixture
- `scripts`: parity 및 성능 측정 하네스, fixture 생성기
- `docs`: [아키텍처](docs/architecture.md), [안정성](docs/stability.ko.md), [known-issues](docs/known-issues.md), [library-api](docs/library-api.ko.md), [examples](docs/examples.ko.md), [성능](docs/performance.md), [exact-100-result](docs/exact-100-result.md) (과거 기록), `docs/images/` (시각적 diff 이미지)
- `jpeg-9f`: upstream IJG 기준 소스

## CI와 Release

GitHub Actions는 push와 pull request마다 `gofmt` 검사, `make vet`, `make test`,
command build, `-race` job을 `persist-credentials: false` 및 읽기 전용 권한으로
실행합니다. 수동 Release workflow(*Actions > Release*, `main`에서 실행)는 읽기
전용 검증(`verify`)과 배포(`release`) 잡을 분리하고, 다음 bump-up 태그를 계산해
Linux/macOS/Windows amd64/arm64 정적 release 바이너리와 `SHA256SUMS`를 빌드한 뒤
git tag와 자동 생성 노트 기반 GitHub Release를 게시하며 Go module proxy를
미리 데워 `go get ...@<tag>`가 바로 동작하게 합니다.

## 라이선스

이 저장소의 원본 Go 코드는 MIT License로 배포합니다. [LICENSE](LICENSE)를
참고하세요.

일부 코드는 Independent JPEG Group의 소프트웨어에서 파생되었거나 이를
기반으로 하며, 해당 부분에는 IJG 라이선스 조건이 함께 적용됩니다. 특히 이
소프트웨어는 Independent JPEG Group의 작업을 일부 기반으로 합니다.
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)와 `jpeg-9f/README`를
참고하세요.
