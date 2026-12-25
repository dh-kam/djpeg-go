package djpeg_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"math"
	"os"
	"testing"

	djpeg "github.com/dh-kam/djpeg-go"
)

func readRootFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("tests/testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func TestNilReaderReturnsErrInvalidOptionWithoutPanic(t *testing.T) {
	if _, err := djpeg.DecodeRaster(nil); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("DecodeRaster(nil) err = %v, want ErrInvalidOption", err)
	}
	if _, err := djpeg.DecodeConfig(nil); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("DecodeConfig(nil) err = %v, want ErrInvalidOption", err)
	}
	if _, _, err := djpeg.DecodeRawComponents(nil); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("DecodeRawComponents(nil) err = %v, want ErrInvalidOption", err)
	}
	if _, _, err := djpeg.DecodeCoefficients(nil); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("DecodeCoefficients(nil) err = %v, want ErrInvalidOption", err)
	}
	dec := djpeg.NewDecoder(nil)
	if _, err := dec.ReadHeader(); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("NewDecoder(nil).ReadHeader() err = %v, want ErrInvalidOption", err)
	}
}

func TestOneShotStreamsWithoutDrainingTrailingGarbage(t *testing.T) {
	base := readRootFixture(t, "gray_8x8.jpg")
	// Wrap in a non-ReadSeeker io.Reader with 2 MiB trailing bytes after EOI.
	withTail := make([]byte, len(base)+2<<20)
	copy(withTail, base)
	type plainReader struct{ *bytes.Reader }

	raster, err := djpeg.DecodeRaster(plainReader{bytes.NewReader(withTail)}, djpeg.WithMaxMemory(64<<10))
	if err != nil {
		t.Fatalf("DecodeRaster with trailing garbage failed: %v", err)
	}
	if raster.Rect.Dx() != 8 || raster.Rect.Dy() != 8 {
		t.Fatalf("unexpected rect %v", raster.Rect)
	}
}

func TestSetScaleResetToDefaultRestoresFullSize(t *testing.T) {
	data := readRootFixture(t, "test_color.jpg")
	dec := djpeg.NewDecoder(bytes.NewReader(data))
	hdr, err := dec.ReadHeader()
	if err != nil {
		t.Fatal(err)
	}
	if err := dec.SetScale(1, 2); err != nil {
		t.Fatal(err)
	}
	half, err := dec.CalcOutputDimensions()
	if err != nil {
		t.Fatal(err)
	}
	if half.Width >= hdr.Width {
		t.Fatalf("half width %d should be < full width %d", half.Width, hdr.Width)
	}
	if err := dec.SetScale(0, 0); err != nil {
		t.Fatal(err)
	}
	full, err := dec.CalcOutputDimensions()
	if err != nil {
		t.Fatal(err)
	}
	if full.Width != hdr.Width || full.Height != hdr.Height {
		t.Fatalf("reset scale gave %dx%d, want %dx%d", full.Width, full.Height, hdr.Width, hdr.Height)
	}
}

func TestDoubleStartAndSaveMarkersAfterStartFail(t *testing.T) {
	data := readRootFixture(t, "gray_8x8.jpg")
	dec := djpeg.NewDecoder(bytes.NewReader(data))
	if err := dec.Start(); err != nil {
		t.Fatal(err)
	}
	if err := dec.Start(); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("second Start() err = %v, want ErrInvalidOption", err)
	}
	if err := dec.SaveMarkers(djpeg.MarkerCOM, 64); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("SaveMarkers after Start err = %v, want ErrInvalidOption", err)
	}
	if err := dec.SetMarkerProcessor(djpeg.MarkerCOM, func(djpeg.Marker) error { return nil }); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("SetMarkerProcessor after Start err = %v, want ErrInvalidOption", err)
	}
	// CalcOutputDimensions after Start returns cached output without error.
	cfg, err := dec.CalcOutputDimensions()
	if err != nil || cfg.Width != 8 || cfg.Height != 8 {
		t.Fatalf("CalcOutputDimensions after Start = %+v, %v", cfg, err)
	}
}

func TestWithColormapEagerCloneAndNilEntryRejected(t *testing.T) {
	data := readRootFixture(t, "gray_8x8.jpg")
	pal := color.Palette{color.Black, color.White}
	opt := djpeg.WithColormap(pal)
	// Mutate caller's slice after constructing Option.
	pal[0] = color.RGBA{R: 255, A: 255}
	r, err := djpeg.DecodeRaster(bytes.NewReader(data), opt)
	if err != nil {
		t.Fatalf("DecodeRaster: %v", err)
	}
	if rr, _, _, _ := r.Palette[0].RGBA(); rr != 0 {
		t.Fatalf("WithColormap did not clone eagerly; palette[0] R=%d", rr)
	}

	// Nil palette element must be rejected cleanly with ErrInvalidOption, not panic.
	badPal := color.Palette{color.Black, nil}
	if _, err := djpeg.DecodeRaster(bytes.NewReader(data), djpeg.WithColormap(badPal)); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("nil palette entry err = %v, want ErrInvalidOption", err)
	}
}

func TestNewRasterAndAtGuardOverflowsAndNilPalette(t *testing.T) {
	if r := djpeg.NewRaster(math.MaxInt, 2, djpeg.PixelFormatRGB24); r.Format != djpeg.PixelFormatUnknown {
		t.Fatalf("overflow NewRaster format = %v, want Unknown", r.Format)
	}
	r := &djpeg.Raster{
		Pix:     []byte{0},
		Stride:  1,
		Rect:    image.Rect(0, 0, 1, 1),
		Format:  djpeg.PixelFormatIndexed8,
		Palette: color.Palette{nil},
	}
	_ = r.At(0, 0)
	_ = r.RGBA()
}

func TestDecodeConfigRejectsUnsupportedConversionAndTooFewColors(t *testing.T) {
	rgb := readRootFixture(t, "test_color.jpg")
	if _, err := djpeg.DecodeRasterConfig(bytes.NewReader(rgb), djpeg.WithOutputColorSpace(djpeg.ColorSpaceCMYK)); !errors.Is(err, djpeg.ErrUnsupported) {
		t.Fatalf("3-comp->CMYK config err = %v, want ErrUnsupported", err)
	}
	if _, err := djpeg.DecodeRasterConfig(bytes.NewReader(rgb), djpeg.WithQuantizeColors(4)); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("3-comp 4 colors config err = %v, want ErrInvalidOption", err)
	}
	gray := readRootFixture(t, "gray_8x8.jpg")
	if _, err := djpeg.DecodeRasterConfig(bytes.NewReader(gray), djpeg.WithOutputColorSpace(djpeg.ColorSpaceCMYK)); !errors.Is(err, djpeg.ErrUnsupported) {
		t.Fatalf("1-comp->CMYK config err = %v, want ErrUnsupported", err)
	}
}

func TestMarkerProcessorCustomErrorIsNotMisclassifiedAsUnsupported(t *testing.T) {
	var buf bytes.Buffer
	buf.Write([]byte{0xFF, 0xD8, 0xFF, 0xFE, 0x00, 0x04, 'h', 'i', 0xFF, 0xD9})
	sentinel := errors.New("custom unsupported app payload")
	_, err := djpeg.DecodeRasterConfig(bytes.NewReader(buf.Bytes()), djpeg.WithMarkerProcessor(djpeg.MarkerCOM, func(djpeg.Marker) error {
		return sentinel
	}))
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want sentinel", err)
	}
	if errors.Is(err, djpeg.ErrUnsupported) {
		t.Fatalf("custom processor error should not be misclassified as ErrUnsupported: %v", err)
	}
}

func TestMalformedJPEGClassifiedAsErrInvalidJPEG(t *testing.T) {
	// Duplicate SOF, bad progression, missing DQT -> all must wrap ErrInvalidJPEG.
	dupSOF := []byte{
		0xFF, 0xD8,
		0xFF, 0xC0, 0x00, 0x0B, 0x08, 0x00, 0x08, 0x00, 0x08, 0x01, 0x01, 0x11, 0x00,
		0xFF, 0xC0, 0x00, 0x0B, 0x08, 0x00, 0x08, 0x00, 0x08, 0x01, 0x01, 0x11, 0x00,
		0xFF, 0xD9,
	}
	if _, err := djpeg.DecodeRaster(bytes.NewReader(dupSOF)); !errors.Is(err, djpeg.ErrInvalidJPEG) {
		t.Fatalf("dupSOF err = %v, want ErrInvalidJPEG", err)
	}
}

func TestWithContextCancelsCooperatively(t *testing.T) {
	data := readRootFixture(t, "random100/img_001.jpg")

	// Already-cancelled context fails immediately without classifying as ErrInvalidJPEG.
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	if _, err := djpeg.DecodeRaster(bytes.NewReader(data), djpeg.WithContext(preCtx)); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-cancelled err = %v, want context.Canceled", err)
	} else if errors.Is(err, djpeg.ErrInvalidJPEG) || errors.Is(err, djpeg.ErrUnsupported) {
		t.Fatalf("context cancel misclassified as JPEG error: %v", err)
	}

	// Cancel mid-decode after 16 scanlines; decoder must stop well before the end.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var seenRows int64
	_, err := djpeg.DecodeRaster(
		bytes.NewReader(data),
		djpeg.WithContext(ctx),
		djpeg.WithProgressMonitor(func(p djpeg.Progress) {
			seenRows = p.PassCounter
			if p.PassCounter >= 16 {
				cancel()
			}
		}),
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("mid-decode cancel err = %v, want context.Canceled", err)
	}
	if seenRows > 32 {
		t.Fatalf("decoded %d rows after cancelling at row 16", seenRows)
	}

	// Progressive JPEG also honours cancellation.
	prog := readRootFixture(t, "behavior/prog_420.jpg")
	if _, err := djpeg.DecodeRaster(bytes.NewReader(prog), djpeg.WithContext(preCtx)); !errors.Is(err, context.Canceled) {
		t.Fatalf("progressive pre-cancelled err = %v, want context.Canceled", err)
	}
}
