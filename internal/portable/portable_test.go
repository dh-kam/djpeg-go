package portable

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"math"
	"testing"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/internal/testutil"
)

func TestScanErrors(t *testing.T) {
	for name, data := range map[string][]byte{
		"empty":        nil,
		"no soi":       []byte("hello world"),
		"truncated":    {0xff, 0xd8, 0xff, 0xe0, 0x00},
		"eoi first":    {0xff, 0xd8, 0xff, 0xd9},
		"bad length":   {0xff, 0xd8, 0xff, 0xe0, 0x00, 0x01},
		"sos no frame": {0xff, 0xd8, 0xff, 0xda, 0x00, 0x02},
	} {
		if _, err := Scan(data); !errors.Is(err, djpeg.ErrInvalidJPEG) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestScanMetadata(t *testing.T) {
	info, err := Scan(testutil.ReadTestdata(t, "random100/img_001.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Width != 138 || info.Height != 443 || len(info.Components) != 3 || info.maxH != 2 || info.maxV != 2 {
		t.Fatalf("%+v", info)
	}
	if !info.baseline || info.progressive || info.Arithmetic {
		t.Fatalf("mode flags %+v", info)
	}
}

func TestScanAdobe(t *testing.T) {
	info, err := Scan(testutil.AdobeCMYKJPEG(t, 2, [4]byte{1, 2, 3, 4}))
	if err != nil {
		t.Fatal(err)
	}
	if !info.SawAdobe || info.adobeTransform != 2 || len(info.Components) != 4 {
		t.Fatalf("%+v", info)
	}
	if cs := info.inputColorSpace(); cs != djpeg.ColorSpaceYCCK {
		t.Fatalf("input color space = %s", cs)
	}
}

func TestPlanFormatRejectsUnsupportedOptions(t *testing.T) {
	info, _ := Scan(testutil.ReadTestdata(t, "random100/img_001.jpg"))
	for name, opt := range map[string]djpeg.Option{
		"scale":    djpeg.WithScale(1, 2),
		"quantize": djpeg.WithQuantizeColors(8),
		"raw":      djpeg.WithRawDataOutput(),
		"cmyk out": djpeg.WithOutputColorSpace(djpeg.ColorSpaceCMYK),
	} {
		o := ResolveOptions([]djpeg.Option{opt})
		if _, err := info.PlanFormat(&o); !errors.Is(err, djpeg.ErrUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
	o := ResolveOptions([]djpeg.Option{djpeg.WithIDCT(djpeg.IDCTFloat), djpeg.WithScale(1, 1)})
	if f, err := info.PlanFormat(&o); err != nil || f != djpeg.PixelFormatRGB24 {
		t.Errorf("quality options must be ignored: %v %v", f, err)
	}
}

func TestParsePNM(t *testing.T) {
	r, err := ParsePNM([]byte("P6\n# c\n2 1\n255\n\x01\x02\x03\x04\x05\x06"))
	if err != nil || r.Format != djpeg.PixelFormatRGB24 || !bytes.Equal(r.Pix, []byte{1, 2, 3, 4, 5, 6}) {
		t.Fatalf("%v %v", r, err)
	}
	// A leading sample byte equal to whitespace must not be swallowed.
	r, err = ParsePNM([]byte("P5 1 1 255\n\x0a"))
	if err != nil || r.Pix[0] != 0x0a {
		t.Fatalf("%v %v", r, err)
	}
	for _, bad := range []string{"", "P7\n1 1\n255\n\x00", "P5\n0 1\n255\n", "P5\n1 1\n255", "P5\n99999 99999\n255\n"} {
		if _, err := ParsePNM([]byte(bad)); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

func TestConvertRasterGrayRGB(t *testing.T) {
	g := djpeg.NewRaster(2, 1, djpeg.PixelFormatGray8)
	g.Pix[0], g.Pix[1] = 10, 200
	rgb, err := ConvertRaster(g, djpeg.PixelFormatRGB24)
	if err != nil || !bytes.Equal(rgb.Pix, []byte{10, 10, 10, 200, 200, 200}) {
		t.Fatalf("%v %v", rgb, err)
	}
	back, err := ConvertRaster(rgb, djpeg.PixelFormatGray8)
	if err != nil || !bytes.Equal(back.Pix, []byte{10, 200}) {
		t.Fatalf("%v %v", back, err)
	}
	if _, err := ConvertRaster(g, djpeg.PixelFormatCMYK32); !errors.Is(err, djpeg.ErrUnsupported) {
		t.Fatalf("err = %v", err)
	}
}

func TestHardeningPortableChecks(t *testing.T) {
	// SOF without SOS before EOI must fail with ErrInvalidJPEG.
	sofNoSOS := []byte{
		0xFF, 0xD8,
		0xFF, 0xC0, 0x00, 0x0B, 0x08, 0x00, 0x08, 0x00, 0x08, 0x01, 0x01, 0x11, 0x00,
		0xFF, 0xD9,
	}
	if _, err := Scan(sofNoSOS); !errors.Is(err, djpeg.ErrInvalidJPEG) {
		t.Fatalf("SOF without SOS err = %v, want ErrInvalidJPEG", err)
	}

	// Lossless SOF3 must be rejected with ErrUnsupported in PlanFormat.
	sof3 := []byte{
		0xFF, 0xD8,
		0xFF, 0xC3, 0x00, 0x0B, 0x08, 0x00, 0x08, 0x00, 0x08, 0x01, 0x01, 0x11, 0x00,
		0xFF, 0xDA, 0x00, 0x08, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00,
		0xFF, 0xD9,
	}
	info, err := Scan(sof3)
	if err != nil {
		t.Fatalf("Scan sof3: %v", err)
	}
	var o djpeg.Options
	if _, err := info.PlanFormat(&o); !errors.Is(err, djpeg.ErrUnsupported) {
		t.Fatalf("SOF3 PlanFormat err = %v, want ErrUnsupported", err)
	}

	// Invalid scale and negative max memory must return ErrInvalidOption.
	validInfo, _ := Scan(testutil.ReadTestdata(t, "gray_8x8.jpg"))
	oBadScale := ResolveOptions([]djpeg.Option{djpeg.WithScale(0, 8)})
	if _, err := validInfo.PlanFormat(&oBadScale); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("bad scale err = %v, want ErrInvalidOption", err)
	}
	oNegMem := ResolveOptions([]djpeg.Option{djpeg.WithMaxMemory(-1)})
	if _, err := validInfo.PlanFormat(&oNegMem); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("negative maxmem err = %v, want ErrInvalidOption", err)
	}

	// RawRasterFromBytes rejects invalid dimensions / unknown format without panic.
	if _, err := RawRasterFromBytes(nil, -1, 4, djpeg.PixelFormatRGB24); err == nil {
		t.Fatal("expected error for negative width")
	}
	if _, err := RawRasterFromBytes(nil, 4, 4, djpeg.PixelFormatUnknown); err == nil {
		t.Fatal("expected error for unknown format")
	}
}

func TestHardeningPortableScanOptionsConvertAndPNM(t *testing.T) {
	// Duplicate SOI, extra SOF bytes, bad sampling > 4, Q-table >= 4 -> ErrInvalidJPEG.
	badStreams := map[string][]byte{
		"dup_soi":     {0xFF, 0xD8, 0xFF, 0xD8, 0xFF, 0xD9},
		"extra_sof":   {0xFF, 0xD8, 0xFF, 0xC0, 0x00, 0x0C, 8, 0, 8, 0, 8, 1, 1, 0x11, 0, 0x99, 0xFF, 0xDA, 0x00, 0x08, 1, 1, 0, 0, 63, 0},
		"bad_samp":    {0xFF, 0xD8, 0xFF, 0xC0, 0x00, 0x0B, 8, 0, 8, 0, 8, 1, 1, 0x51, 0, 0xFF, 0xDA, 0x00, 0x08, 1, 1, 0, 0, 63, 0},
		"bad_qt":      {0xFF, 0xD8, 0xFF, 0xC0, 0x00, 0x0B, 8, 0, 8, 0, 8, 1, 1, 0x11, 4, 0xFF, 0xDA, 0x00, 0x08, 1, 1, 0, 0, 63, 0},
		"short_sos":   {0xFF, 0xD8, 0xFF, 0xC0, 0x00, 0x0B, 8, 0, 8, 0, 8, 1, 1, 0x11, 0, 0xFF, 0xDA, 0x00, 0x02},
		"reserved_02": {0xFF, 0xD8, 0xFF, 0x02, 0x00, 0x02, 0xFF, 0xD9},
	}
	for name, data := range badStreams {
		if _, err := Scan(data); !errors.Is(err, djpeg.ErrInvalidJPEG) {
			t.Errorf("%s: Scan err = %v, want ErrInvalidJPEG", name, err)
		}
	}

	// Precision < 8 must return ErrInvalidJPEG in PlanFormat (not ErrUnsupported).
	badPrec := []byte{
		0xFF, 0xD8,
		0xFF, 0xC0, 0x00, 0x0B, 4, 0, 8, 0, 8, 1, 1, 0x11, 0,
		0xFF, 0xDA, 0x00, 0x08, 1, 1, 0, 0, 63, 0,
	}
	infoBadPrec, err := Scan(badPrec)
	if err != nil {
		t.Fatalf("Scan badPrec: %v", err)
	}
	var zeroOpts djpeg.Options
	if _, err := infoBadPrec.PlanFormat(&zeroOpts); !errors.Is(err, djpeg.ErrInvalidJPEG) {
		t.Fatalf("precision=4 PlanFormat err = %v, want ErrInvalidJPEG", err)
	}

	// Nil receiver / nil options in PlanFormat must not panic.
	validInfo, _ := Scan(testutil.ReadTestdata(t, "gray_8x8.jpg"))
	if _, err := validInfo.PlanFormat(nil); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("PlanFormat(nil) err = %v, want ErrInvalidOption", err)
	}
	if _, err := (*Info)(nil).PlanFormat(&zeroOpts); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("nil Info PlanFormat err = %v, want ErrInvalidOption", err)
	}

	// BufferedImage -> ErrUnsupported; invalid gamma/enum -> ErrInvalidOption.
	oBuf := ResolveOptions([]djpeg.Option{djpeg.WithBufferedImage()})
	if _, err := validInfo.PlanFormat(&oBuf); !errors.Is(err, djpeg.ErrUnsupported) {
		t.Fatalf("BufferedImage err = %v, want ErrUnsupported", err)
	}
	for name, opt := range map[string]djpeg.Option{
		"nan_gamma": djpeg.WithOutputGamma(math.NaN()),
		"neg_gamma": djpeg.WithOutputGamma(-1),
		"bad_idct":  djpeg.WithIDCT(djpeg.IDCTMethod(99)),
		"bad_ups":   djpeg.WithUpsampling(djpeg.UpsamplingMode(99)),
	} {
		o := ResolveOptions([]djpeg.Option{opt})
		if _, err := validInfo.PlanFormat(&o); !errors.Is(err, djpeg.ErrInvalidOption) {
			t.Errorf("%s: PlanFormat err = %v, want ErrInvalidOption", name, err)
		}
	}

	// Nil and typed-nil guards in ConvertRaster / RasterFromImage / GrayFromYCbCr.
	if _, err := ConvertRaster(nil, djpeg.PixelFormatRGB24); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("ConvertRaster(nil) err = %v", err)
	}
	if _, err := RasterFromImage(nil); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("RasterFromImage(nil) err = %v", err)
	}
	var nilGray *image.Gray
	if _, err := RasterFromImage(nilGray); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("RasterFromImage(typed nil) err = %v", err)
	}
	if got := GrayFromYCbCr(nil); got != nil {
		t.Fatalf("GrayFromYCbCr(nil) = %v, want nil", got)
	}

	// ReadAllContextLimit respects context and byte cap.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ReadAllContextLimit(ctx, bytes.NewReader([]byte{1, 2, 3}), 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ReadAllContextLimit err = %v", err)
	}
	if _, err := ReadAllContextLimit(context.Background(), bytes.NewReader(make([]byte, 32)), 16); !errors.Is(err, djpeg.ErrMemoryLimit) {
		t.Fatalf("over-limit ReadAllContextLimit err = %v, want ErrMemoryLimit", err)
	}

	// ParsePNM inline # comments and \r-terminated comments.
	r, err := ParsePNM([]byte("P5#inline\r2#w\n1\n255#c\n\x11\x22"))
	if err != nil || !bytes.Equal(r.Pix, []byte{0x11, 0x22}) {
		t.Fatalf("ParsePNM inline comments = %v, %v", r, err)
	}
}

func TestHardeningAdversarialPortableDifferentialAndConvertPanics(t *testing.T) {
	// [H5] Post-SOS APP14(transform=0) on 3-comp {1,2,3} triggers StdlibColorSpaceConflict.
	postSOS := []byte{
		0xFF, 0xD8,
		0xFF, 0xC0, 0x00, 17, 8, 0, 8, 0, 8, 3, 1, 0x11, 0, 2, 0x11, 0, 3, 0x11, 0,
		0xFF, 0xDA, 0x00, 12, 3, 1, 0, 2, 0, 3, 0, 0, 63, 0,
		0x00,
		0xFF, 0xEE, 0x00, 14, 'A', 'd', 'o', 'b', 'e', 0, 100, 0, 0, 0, 0, 0,
		0xFF, 0xD9,
	}
	infoPost, err := Scan(postSOS)
	if err != nil {
		t.Fatalf("Scan postSOS: %v", err)
	}
	if !infoPost.StdlibColorSpaceConflict() {
		t.Fatal("post-SOS APP14(transform=0) failed to trigger StdlibColorSpaceConflict")
	}

	// [H5] Short JFIF APP0 (5..13 bytes) + APP14(transform=0) triggers conflict,
	// and valid JFIF APP0 followed by JFXX APP0 + APP14(transform=0) triggers conflict.
	shortJFIF := []byte{
		0xFF, 0xD8,
		0xFF, 0xE0, 0x00, 7, 'J', 'F', 'I', 'F', 0,
		0xFF, 0xEE, 0x00, 14, 'A', 'd', 'o', 'b', 'e', 0, 100, 0, 0, 0, 0, 0,
		0xFF, 0xC0, 0x00, 17, 8, 0, 8, 0, 8, 3, 'R', 0x11, 0, 'G', 0x11, 0, 'B', 0x11, 0,
		0xFF, 0xDA, 0x00, 12, 3, 'R', 0, 'G', 0, 'B', 0, 0, 63, 0,
		0xFF, 0xD9,
	}
	if info, err := Scan(shortJFIF); err != nil || !info.StdlibColorSpaceConflict() {
		t.Fatalf("short JFIF conflict = (%v, %v), want conflict=true", info != nil && info.StdlibColorSpaceConflict(), err)
	}
	jfifThenJFXX := []byte{
		0xFF, 0xD8,
		0xFF, 0xE0, 0x00, 16, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0,
		0xFF, 0xE0, 0x00, 8, 'J', 'F', 'X', 'X', 0, 0x10,
		0xFF, 0xEE, 0x00, 14, 'A', 'd', 'o', 'b', 'e', 0, 100, 0, 0, 0, 0, 0,
		0xFF, 0xC0, 0x00, 17, 8, 0, 8, 0, 8, 3, 10, 0x11, 0, 20, 0x11, 0, 30, 0x11, 0,
		0xFF, 0xDA, 0x00, 12, 3, 10, 0, 20, 0, 30, 0, 0, 63, 0,
		0xFF, 0xD9,
	}
	if info, err := Scan(jfifThenJFXX); err != nil || !info.StdlibColorSpaceConflict() {
		t.Fatalf("JFIF+JFXX conflict = (%v, %v), want conflict=true", info != nil && info.StdlibColorSpaceConflict(), err)
	}

	// [H5] Duplicate SOF component IDs [0x01, 0x22, 0x22] must infer BG-YCC and fail PlanFormat.
	dupBGYCC := []byte{
		0xFF, 0xD8,
		0xFF, 0xC0, 0x00, 17, 8, 0, 8, 0, 8, 3, 0x01, 0x11, 0, 0x22, 0x11, 0, 0x22, 0x11, 0,
		0xFF, 0xDA, 0x00, 12, 3, 0x01, 0, 0x22, 0, 0x22, 0, 0, 63, 0,
		0xFF, 0xD9,
	}
	infoDup, err := Scan(dupBGYCC)
	if err != nil {
		t.Fatalf("Scan dupBGYCC: %v", err)
	}
	if !infoDup.HasDuplicateComponentID() || infoDup.InputColorSpace() != djpeg.ColorSpaceBigGamutYCbCr {
		t.Fatalf("dupBGYCC dup=%v cs=%s", infoDup.HasDuplicateComponentID(), infoDup.InputColorSpace())
	}
	var zeroOpts djpeg.Options
	if _, err := infoDup.PlanFormat(&zeroOpts); !errors.Is(err, djpeg.ErrUnsupported) {
		t.Fatalf("dupBGYCC PlanFormat err = %v, want ErrUnsupported", err)
	}

	// [L1] Valid 16-bit lossless SOF3 must report ErrUnsupported, not ErrInvalidJPEG.
	sof3_16 := []byte{
		0xFF, 0xD8,
		0xFF, 0xC3, 0x00, 11, 16, 0, 8, 0, 8, 1, 1, 0x11, 0,
		0xFF, 0xDA, 0x00, 8, 1, 1, 0, 0, 0, 0,
		0xFF, 0xD9,
	}
	infoLossless, err := Scan(sof3_16)
	if err != nil {
		t.Fatalf("Scan sof3_16: %v", err)
	}
	if _, err := infoLossless.PlanFormat(&zeroOpts); !errors.Is(err, djpeg.ErrUnsupported) {
		t.Fatalf("16-bit SOF3 PlanFormat err = %v, want ErrUnsupported", err)
	}

	// [L1] Empty colormap returns ErrInvalidOption; nil *Info NativeFormat/Config safe.
	oEmptyMap := ResolveOptions([]djpeg.Option{djpeg.WithColormap(color.Palette{})})
	if err := ValidateOptions(&oEmptyMap); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("empty Colormap ValidateOptions err = %v, want ErrInvalidOption", err)
	}
	if _, err := (*Info)(nil).NativeFormat(); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("nil Info NativeFormat err = %v, want ErrInvalidOption", err)
	}
	_ = (*Info)(nil).Config(djpeg.PixelFormatGray8)

	// [H6] Non-canonical negative Rect (including Stride==0 div-by-zero) and negative YCbCr stride must not panic.
	badGrayZeroStride := &image.Gray{
		Pix:    []byte{},
		Stride: 0,
		Rect:   image.Rectangle{Min: image.Pt(10, 0), Max: image.Pt(5, 2)}, // w = -5, h = 2
	}
	if _, err := RasterFromImage(badGrayZeroStride); !errors.Is(err, djpeg.ErrInvalidJPEG) {
		t.Fatalf("negative w Stride=0 err = %v, want ErrInvalidJPEG", err)
	}
	badGrayPosStride := &image.Gray{
		Pix:    make([]byte, 32),
		Stride: 8,
		Rect:   image.Rectangle{Min: image.Pt(10, 0), Max: image.Pt(5, 2)},
	}
	if _, err := RasterFromImage(badGrayPosStride); !errors.Is(err, djpeg.ErrInvalidJPEG) {
		t.Fatalf("negative w Stride>0 err = %v, want ErrInvalidJPEG", err)
	}
	badYCbCr := &image.YCbCr{
		Y:              make([]byte, 10),
		Cb:             make([]byte, 10),
		Cr:             make([]byte, 10),
		YStride:        -5,
		CStride:        -5,
		SubsampleRatio: image.YCbCrSubsampleRatio444,
		Rect:           image.Rect(0, 0, 10, 2),
	}
	if _, err := RasterFromImage(badYCbCr); !errors.Is(err, djpeg.ErrInvalidJPEG) {
		t.Fatalf("negative YCbCr stride err = %v, want ErrInvalidJPEG", err)
	}
}
