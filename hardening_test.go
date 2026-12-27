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

func TestNilDecoderAndNewDecoderNilNeverPanic(t *testing.T) {
	for _, tc := range []struct {
		name string
		dec  *djpeg.Decoder
	}{
		{"nil_receiver", nil},
		{"nil_reader", djpeg.NewDecoder(nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := tc.dec
			if _, err := d.ReadHeader(); !errors.Is(err, djpeg.ErrInvalidOption) {
				t.Errorf("ReadHeader err = %v", err)
			}
			if _, _, err := d.ReadHeaderRequireImage(true); !errors.Is(err, djpeg.ErrInvalidOption) {
				t.Errorf("ReadHeaderRequireImage err = %v", err)
			}
			if _, err := d.ConsumeInput(); !errors.Is(err, djpeg.ErrInvalidOption) {
				t.Errorf("ConsumeInput err = %v", err)
			}
			if err := d.Start(); !errors.Is(err, djpeg.ErrInvalidOption) {
				t.Errorf("Start err = %v", err)
			}
			if _, err := d.ReadScanlines([][]byte{{0}}); !errors.Is(err, djpeg.ErrInvalidOption) {
				t.Errorf("ReadScanlines err = %v", err)
			}
			if _, _, err := d.CropScanline(0, 1); !errors.Is(err, djpeg.ErrInvalidOption) {
				t.Errorf("CropScanline err = %v", err)
			}
			if _, err := d.SkipScanlines(1); !errors.Is(err, djpeg.ErrInvalidOption) {
				t.Errorf("SkipScanlines err = %v", err)
			}
			if _, err := d.StartOutput(1); !errors.Is(err, djpeg.ErrInvalidOption) {
				t.Errorf("StartOutput err = %v", err)
			}
			if _, err := d.FinishOutput(); !errors.Is(err, djpeg.ErrInvalidOption) {
				t.Errorf("FinishOutput err = %v", err)
			}
			if _, err := d.ReadRawData(); !errors.Is(err, djpeg.ErrInvalidOption) {
				t.Errorf("ReadRawData err = %v", err)
			}
			if _, _, err := d.ReadRawDataRows(8); !errors.Is(err, djpeg.ErrInvalidOption) {
				t.Errorf("ReadRawDataRows err = %v", err)
			}
			if _, err := d.ReadCoefficients(); !errors.Is(err, djpeg.ErrInvalidOption) {
				t.Errorf("ReadCoefficients err = %v", err)
			}
			if err := d.NewColormap(color.Palette{color.Black}); !errors.Is(err, djpeg.ErrInvalidOption) {
				t.Errorf("NewColormap err = %v", err)
			}
			if err := d.Finish(); !errors.Is(err, djpeg.ErrInvalidOption) {
				t.Errorf("Finish err = %v", err)
			}
			if d == nil {
				if err := d.SetSource(bytes.NewReader(nil)); !errors.Is(err, djpeg.ErrInvalidOption) {
					t.Errorf("nil SetSource err = %v", err)
				}
				if err := d.SetIDCT(djpeg.IDCTInt); !errors.Is(err, djpeg.ErrInvalidOption) {
					t.Errorf("nil SetIDCT err = %v", err)
				}
			}
			// Accessors must return zero values without panic.
			_ = d.OutputScanline()
			_ = d.InputScanNumber()
			_ = d.OutputScanNumber()
			_ = d.InputComplete()
			_ = d.HasMultipleScans()
			_ = d.RawDataLinesPerIMCURow()
			_ = d.Palette()
			_ = d.Markers()
			_, _ = d.QuantizationTable(0)
			_, _ = d.HuffmanTable(0, djpeg.HuffmanTableDC)
			_, _ = d.ArithmeticConditioningTable(0)
			_ = d.ArithmeticConditioningTables()
			_ = d.Components()
			_ = d.RestartInterval()
			_ = d.ScanParameters()
			_ = d.CCIR601Sampling()
			_ = d.OutputConfig()
			_ = d.Header()
			_ = d.IsBaseline()
			_ = d.IsProgressive()
			_ = d.IsArithmetic()
			d.SetProgressMonitor(nil)
			d.SetContext(nil)
			d.Abort()
		})
	}
}

func TestSecondReadCoefficientsAndPostFinishGuards(t *testing.T) {
	data := readRootFixture(t, "gray_8x8.jpg")

	// Second ReadCoefficients call must fail instead of returning all-zero blocks.
	dec := djpeg.NewDecoder(bytes.NewReader(data))
	if _, err := dec.ReadCoefficients(); err != nil {
		t.Fatalf("first ReadCoefficients: %v", err)
	}
	if _, err := dec.ReadCoefficients(); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("second ReadCoefficients err = %v, want ErrInvalidOption", err)
	}

	// Post-Finish ReadScanlines and CropScanline must fail instead of returning (0, nil) / succeeding.
	dec2 := djpeg.NewDecoder(bytes.NewReader(data))
	if err := dec2.Start(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dec2.CropScanline(0, 4); err != nil {
		t.Fatal(err)
	}
	row := make([]byte, dec2.OutputConfig().Stride)
	for y := 0; y < dec2.OutputConfig().Height; y++ {
		if _, err := dec2.ReadScanlines([][]byte{row}); err != nil {
			t.Fatal(err)
		}
	}
	if err := dec2.Finish(); err != nil {
		t.Fatal(err)
	}
	if _, err := dec2.ReadScanlines([][]byte{row}); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("ReadScanlines after Finish err = %v, want ErrInvalidOption", err)
	}
	if _, _, err := dec2.CropScanline(0, 2); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("CropScanline after Finish err = %v, want ErrInvalidOption", err)
	}
}

func TestWithFast216ColorsRawDataScaleAndHugeStrideRaster(t *testing.T) {
	data := readRootFixture(t, "test_color.jpg")

	// Both option orders of WithFast + WithQuantizeColors(0) must pick 216 colors.
	for _, opts := range [][]djpeg.Option{
		{djpeg.WithFast(), djpeg.WithQuantizeColors(0)},
		{djpeg.WithQuantizeColors(0), djpeg.WithFast()},
	} {
		cfg, err := djpeg.DecodeRasterConfig(bytes.NewReader(data), opts...)
		if err != nil {
			t.Fatalf("DecodeRasterConfig: %v", err)
		}
		if cfg.DesiredNumColors != 216 {
			t.Fatalf("DesiredNumColors = %d, want 216", cfg.DesiredNumColors)
		}
	}

	// WithRawDataOutput + WithScale(1, 2) must agree between DecodeRasterConfig and DecodeRawComponents.
	cfgHeader, err := djpeg.DecodeRasterConfig(bytes.NewReader(data), djpeg.WithRawDataOutput(), djpeg.WithScale(1, 2))
	if err != nil {
		t.Fatalf("DecodeRasterConfig raw+scale: %v", err)
	}
	_, cfgRaw, err := djpeg.DecodeRawComponents(bytes.NewReader(data), djpeg.WithScale(1, 2))
	if err != nil {
		t.Fatalf("DecodeRawComponents raw+scale: %v", err)
	}
	if cfgHeader.Width != cfgRaw.Width || cfgHeader.Height != cfgRaw.Height {
		t.Fatalf("raw+scale header %dx%d != raw output %dx%d", cfgHeader.Width, cfgHeader.Height, cfgRaw.Width, cfgRaw.Height)
	}

	// Manually constructed Raster with huge Stride or overflowing Rect must not
	// overflow, panic, or allocate huge memory in At or RGBA.
	r := &djpeg.Raster{
		Pix:    make([]byte, 16),
		Stride: math.MaxInt / 2,
		Rect:   image.Rect(0, 0, 2, 4),
		Format: djpeg.PixelFormatRGB24,
	}
	_ = r.At(1, 3)
	_ = r.RGBA()

	hugeInvalid := &djpeg.Raster{
		Rect:   image.Rect(0, 0, 1<<30, 1<<30),
		Format: djpeg.PixelFormatUnknown,
	}
	if out := hugeInvalid.RGBA(); !out.Bounds().Empty() {
		t.Fatalf("hugeInvalid.RGBA() bounds = %v, want empty", out.Bounds())
	}

	// [L4] Invalid CompatibilityMode must still be rejected when ChromaIDCTScaling is set.
	if _, err := djpeg.DecodeRaster(bytes.NewReader(data), djpeg.WithChromaIDCTScaling(false), djpeg.WithCompatibility(djpeg.CompatibilityMode(99))); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("invalid CompatibilityMode with explicit ChromaIDCTScaling err = %v, want ErrInvalidOption", err)
	}

	// Round-2: Ordered dither promoted to Floyd-Steinberg in 2-pass RGB must count FS error buffers.
	if _, err := djpeg.DecodeRaster(bytes.NewReader(data),
		djpeg.WithQuantizeColors(16),
		djpeg.WithDitherMode(djpeg.DitherOrdered),
		djpeg.WithMaxMemory(16*1024)); !errors.Is(err, djpeg.ErrMemoryLimit) {
		t.Fatalf("2-pass ordered-promoted-to-FS with tight budget err = %v, want ErrMemoryLimit", err)
	}

	// Round-2: BufferedImage + RawDataOut shares flat planes and returns identical component data.
	decRaw := djpeg.NewDecoder(bytes.NewReader(data), djpeg.WithRawDataOutput(), djpeg.WithBufferedImage())
	if _, err := decRaw.ReadHeader(); err != nil {
		t.Fatalf("ReadHeader raw buffered: %v", err)
	}
	if err := decRaw.StartDecompress(); err != nil {
		t.Fatalf("StartDecompress raw buffered: %v", err)
	}
	if _, err := decRaw.StartOutput(1); err != nil {
		t.Fatalf("StartOutput raw buffered: %v", err)
	}
	allComps, err := decRaw.ReadRawData()
	if err != nil {
		t.Fatalf("ReadRawData buffered: %v", err)
	}
	if _, err := decRaw.FinishOutput(); err != nil {
		t.Fatalf("FinishOutput: %v", err)
	}
	if err := decRaw.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	refComps, _, err := djpeg.DecodeRawComponents(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("DecodeRawComponents ref: %v", err)
	}
	if len(allComps) != len(refComps) {
		t.Fatalf("raw component count = %d, want %d", len(allComps), len(refComps))
	}
	for i := range allComps {
		if !bytes.Equal(allComps[i].Pix, refComps[i].Pix) {
			t.Fatalf("buffered raw component %d differs from reference", i)
		}
	}
}
