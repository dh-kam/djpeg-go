# API 안정성과 버전 정책

이 문서는 SDK 사용자가 신뢰할 수 있는 범위를 설명합니다. 1.0 이전 모듈을 위한 정책이며,
아래 등급은 각 부분의 호환성을 얼마나 신경 써서 유지하는지를 뜻할 뿐 앞으로 아무것도
바뀌지 않는다는 약속은 아닙니다.

## 버전

- `djpeg.Version()`은 라이브러리 버전을 반환합니다. 링크 시점 값이 있으면 그 값, 의존성으로
  쓰인 경우 Go 빌드 정보의 모듈 버전, 그 외에는 `devel`입니다.
- `djpeg.UpstreamVersion`은 추적 중인 IJG libjpeg 릴리스(`9f`)입니다.
- 릴리스 태그는 `vSEMVER-YYYYMM.seq-UPSTREAM` 형식입니다(예: `v0.1.0-202605.1-9f`, README
  참고). Go의 pre-release 스타일 버전이므로 `@latest`에 의존하지 말고 `go.mod`에 버전을
  명시해 고정하세요.
- 최소 Go 버전은 `go.mod`의 `go` 지시어입니다.

## 등급

### 1등급 - 안정 표면

가능하면 바꾸지 않습니다. 불가피하면 릴리스 노트에 알리고, 기존 형태를 deprecated 별칭으로
최소 한 릴리스 동안 유지합니다.

- `codec` 패키지: `NewDecoder`, `Config`(`Backends`, `Options`, `MaxInputBytes` 필드),
  `Backend`와 상수, `Decoder`, `Result`, `ConfigResult`, `ErrInvalidConfig`,
  `ErrInputTooLarge`.
- root 패키지의 one-shot 디코딩: `Decode`, `DecodeConfig`, `DecodeRaster`,
  `DecodeRasterConfig`와 `...WithOptions` 형태.
- 데이터 타입: `Raster`, `NewRaster`, `PixelFormat`, `ColorSpace`, `Config`.
- 옵션: `Option`, `Options`, `With...` 생성자.
- 에러: `ErrInvalidJPEG`, `ErrUnsupported`, `ErrInvalidOption`, `ErrMemoryLimit`
  (`errors.Is`로 비교).
- `Version`, `UpstreamVersion`, `ModulePath`.

`codec.Decoder`는 사용자가 구현하는 것이 아니라 호출하는 인터페이스입니다. 마이너 릴리스에서
메서드가 추가될 수 있으며(`...Context` 메서드도 첫 릴리스 전에 이렇게 추가되었습니다), 호출자는
영향을 받지 않습니다.

### 2등급 - 고급, libjpeg 호환

root 패키지의 저수준 `Decoder`(scanline 읽기, buffered-image pass, coefficient와 raw
component 출력, 변경 가능한 decoder 파라미터, saved marker와 marker processor, 양자화/Huffman
table 접근)입니다. libjpeg 의미론을 따르며 동작은 안정적이지만, 1.0 이전에는 마이너 릴리스에서
시그니처가 바뀔 수 있고 변경은 릴리스 노트에 기록합니다.

### 3등급 - 호환성 약속 없음

- `internal/` 아래 전체(다른 모듈에서 접근 불가).
- `cmd/djpeg` 명령줄: PPM/PGM 이외의 플래그와 출력 형식은 parity/디버깅 도구이며 API가
  아닙니다.
- ImageMagick 기반 참조 디코더: 이 저장소의 parity 테스트 전용이며 어디에도 노출하지 않습니다.

## 동작 보장

- **기본 디코딩**은 IJG 9f(`djpeg -dct int`)와의 픽셀 단위 일치를 목표로 하며
  `tests/testdata/random100`으로 측정합니다([exact-100-result.md](exact-100-result.md)).
  기본 출력의 변경은 breaking change로 취급합니다.
- **`CompatibilityLibjpegTurbo`**는 순수 libjpeg-turbo 2.x 에뮬레이션으로, random100과 fixture
  코퍼스에서 ImageMagick 7 / libjpeg-turbo 2.1과 픽셀 단위로 일치합니다(libjpeg-turbo에 없는
  big-gamut YCC 제외). 출력은 behavior golden 테스트로 고정됩니다.
- **`CompatibilityPopplerPDF`**는 현재 동일하게 동작하며 Poppler/ImageMagick 스타일 PDF DCT 출력을 목표로 하며, random100과
  fixture 코퍼스에서 libjpeg-turbo 2.1(ImageMagick 7)과 픽셀 단위로 일치합니다. libjpeg-turbo에
  없는 big-gamut YCC만 예외입니다. 추가 보정은 릴리스 노트에 명시합니다.
- **출력 레이아웃**은 백엔드와 무관하게 Gray8, RGB24, CMYK32입니다. CMYK 샘플은 libjpeg 원본
  극성을 유지합니다(Adobe 파일은 반전된 CMYK, 0 = 잉크 최대).
- `BackendStdlib`은 `image/jpeg`로 디코딩합니다. 크로마 업샘플링과 반올림이 IJG 정확 경로와
  달라서 픽셀이 `djpeg` 백엔드와 비슷하지만 동일하지는 않습니다. 정확한 출력이 필요하면
  `BackendDjpeg`를 먼저 두세요.
- **동시성**: `codec.Decoder`와 root의 one-shot 함수는 동시 호출이 안전합니다. root `Decoder`
  값은 동시 사용이 안전하지 않습니다.

## Deprecation

Deprecated 식별자(현재 `WithTurboFancy`, `CompatibilityTurboFancy`; `CompatibilityPopplerPDF`로
대체)에는 `Deprecated:` 주석이 붙고 제거 전 최소 한 릴리스 동안 유지합니다.
