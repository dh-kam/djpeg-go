package output

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
)

type errAfterNWriter struct {
	limit int
	n     int
	err   error
}

func (w *errAfterNWriter) Write(p []byte) (int, error) {
	if w.n >= w.limit {
		return 0, w.err
	}
	rem := w.limit - w.n
	if len(p) <= rem {
		w.n += len(p)
		return len(p), nil
	}
	w.n += rem
	return rem, w.err
}

func TestBMPQuantizedColorAndGrayscaleWriteValid8BitIndexedFiles(t *testing.T) {
	t.Parallel()

	// 1. Quantized color BMP: 5x2 with 4-color palette.
	cmColor := &Colormap{
		Maps: [][]uint8{
			{255, 0, 0, 255}, // R
			{0, 255, 0, 255}, // G
			{0, 0, 255, 255}, // B
		},
		NumColors: 4,
	}
	var buf bytes.Buffer
	w := &bmpWriter{}
	info := &ImageInfo{
		Width:          5,
		Height:         2,
		NumComponents:  3,
		ColorSpace:     ColorSpaceRGB,
		QuantizeColors: true,
		Colormap:       cmColor,
		DensityUnit:    1,
		XDensity:       72,
		YDensity:       72,
	}
	if err := w.Start(&buf, info); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := w.WriteScanline([]byte{0, 1, 2, 3, 0}); err != nil {
		t.Fatalf("WriteScanline 0: %v", err)
	}
	if err := w.WriteScanline([]byte{3, 2, 1, 0, 3}); err != nil {
		t.Fatalf("WriteScanline 1: %v", err)
	}
	if err := w.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	data := buf.Bytes()
	// 8-bit row width for width=5 is (5+3)&^3 = 8 bytes; 2 rows = 16 bytes.
	// Header: 14 + 40 + 256*4 = 1078. Total = 1094.
	if len(data) != 1094 {
		t.Fatalf("quantized color BMP size = %d, want 1094", len(data))
	}
	if got := binary.LittleEndian.Uint32(data[2:6]); got != 1094 {
		t.Fatalf("bfSize = %d, want 1094", got)
	}
	if got := binary.LittleEndian.Uint16(data[28:30]); got != 8 {
		t.Fatalf("biBitCount = %d, want 8", got)
	}
	// DPI 72 -> round(72 * 10000 / 254) = 2835 pixels/meter.
	if got := binary.LittleEndian.Uint32(data[38:42]); got != 2835 {
		t.Fatalf("biXPelsPerMeter = %d, want 2835", got)
	}
	// Bottom-up pixels: row 1 first, then row 0.
	if !bytes.Equal(data[1078:1083], []byte{3, 2, 1, 0, 3}) {
		t.Fatalf("bottom row indices = %v, want [3 2 1 0 3]", data[1078:1083])
	}
	if !bytes.Equal(data[1086:1091], []byte{0, 1, 2, 3, 0}) {
		t.Fatalf("top row indices = %v, want [0 1 2 3 0]", data[1086:1091])
	}

	// 2. Quantized grayscale BMP must write palette indices directly without double-demapping.
	cmGray := &Colormap{
		Maps:      [][]uint8{{10, 200}},
		NumColors: 2,
	}
	buf.Reset()
	wg := &bmpWriter{}
	infoG := &ImageInfo{
		Width:          2,
		Height:         1,
		NumComponents:  1,
		ColorSpace:     ColorSpaceGrayscale,
		QuantizeColors: true,
		Colormap:       cmGray,
	}
	if err := wg.Start(&buf, infoG); err != nil {
		t.Fatalf("Start gray: %v", err)
	}
	if err := wg.WriteScanline([]byte{0, 1}); err != nil {
		t.Fatalf("WriteScanline gray: %v", err)
	}
	if err := wg.Finish(); err != nil {
		t.Fatalf("Finish gray: %v", err)
	}
	gdata := buf.Bytes()
	if gdata[1078] != 0 || gdata[1079] != 1 {
		t.Fatalf("gray quantized BMP pixels = [%d %d], want indices [0 1]", gdata[1078], gdata[1079])
	}
	// Palette entry 0 -> 10, entry 1 -> 200.
	if gdata[54] != 10 || gdata[58] != 200 {
		t.Fatalf("gray quantized BMP palette = [%d %d], want [10 200]", gdata[54], gdata[58])
	}
}

func TestGIFAndRLEPropagateWriteErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("disk full")
	info := &ImageInfo{
		Width:         4,
		Height:        2,
		NumComponents: 1,
		ColorSpace:    ColorSpaceGrayscale,
	}

	for _, tc := range []struct {
		name string
		w    Writer
	}{
		{"gif", &gifWriter{}},
		{"gif0", &gifWriter{uncompressed: true}},
		{"rle", &rleWriter{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fw := &errAfterNWriter{limit: 10, err: sentinel}
			if err := tc.w.Start(fw, info); err != nil {
				t.Fatalf("Start: %v", err)
			}
			for y := 0; y < info.Height; y++ {
				if err := tc.w.WriteScanline([]byte{1, 2, 3, 4}); err != nil {
					t.Fatalf("WriteScanline: %v", err)
				}
			}
			if err := tc.w.Finish(); !errors.Is(err, sentinel) {
				t.Fatalf("Finish err = %v, want %v", err, sentinel)
			}
		})
	}
}

func TestReadColorMapP6DoesNotSwallowWhitespaceOrHashPixelBytes(t *testing.T) {
	t.Parallel()

	// P6 2x1 255\n followed by pixel0 = (0x20, 0x0A, 0x23) (' ', '\n', '#'), pixel1 = (0x09, 0x0D, 0xFF).
	var buf bytes.Buffer
	buf.WriteString("P6\n2 1\n255\n")
	buf.Write([]byte{0x20, 0x0A, 0x23, 0x09, 0x0D, 0xFF})

	cm, err := ReadColorMap(&buf)
	if err != nil {
		t.Fatalf("ReadColorMap P6: %v", err)
	}
	if cm.NumColors != 2 {
		t.Fatalf("NumColors = %d, want 2", cm.NumColors)
	}
	if cm.Maps[0][0] != 0x20 || cm.Maps[1][0] != 0x0A || cm.Maps[2][0] != 0x23 {
		t.Fatalf("pixel 0 = (%#x,%#x,%#x), want (0x20,0x0a,0x23)", cm.Maps[0][0], cm.Maps[1][0], cm.Maps[2][0])
	}
	if cm.Maps[0][1] != 0x09 || cm.Maps[1][1] != 0x0D || cm.Maps[2][1] != 0xFF {
		t.Fatalf("pixel 1 = (%#x,%#x,%#x), want (0x09,0x0d,0xff)", cm.Maps[0][1], cm.Maps[1][1], cm.Maps[2][1])
	}
	if !cm.RGBSource {
		t.Fatal("expected RGBSource == true")
	}
}

func TestReadColorMapRejectsOver256ColorsAndBadP3Values(t *testing.T) {
	t.Parallel()

	// P6 with 257 distinct colors must fail immediately.
	var p6 bytes.Buffer
	p6.WriteString("P6\n257 1\n255\n")
	for i := 0; i < 257; i++ {
		p6.Write([]byte{byte(i & 0xFF), byte(i >> 8), 0})
	}
	if _, err := ReadColorMap(&p6); err == nil {
		t.Fatal("expected error for PPM map with >256 unique colors")
	}

	// P3 value > 255 must fail.
	if _, err := ReadColorMap(strings.NewReader("P3\n1 1\n255\n300 0 0\n")); err == nil {
		t.Fatal("expected error for P3 sample > 255")
	}
}

func TestWritersRejectInvalidInfoAndShortScanlines(t *testing.T) {
	t.Parallel()

	for _, f := range []Format{FormatPPM, FormatBMP, FormatBMPOS2, FormatGIF, FormatGIF0, FormatTarga, FormatRLE} {
		w, err := NewWriter(f)
		if err != nil {
			t.Fatalf("NewWriter(%s): %v", f, err)
		}
		if err := w.Start(&bytes.Buffer{}, nil); err == nil {
			t.Errorf("%s: expected error for nil ImageInfo", f)
		}
		if err := w.Start(&bytes.Buffer{}, &ImageInfo{Width: 0, Height: 1, ColorSpace: ColorSpaceGrayscale}); err == nil {
			t.Errorf("%s: expected error for zero width", f)
		}
		if err := w.Start(&bytes.Buffer{}, &ImageInfo{Width: 4, Height: 1, ColorSpace: ColorSpaceGrayscale, NumComponents: 1}); err != nil {
			t.Fatalf("%s Start valid gray: %v", f, err)
		}
		if err := w.WriteScanline([]byte{1, 2}); err == nil {
			t.Errorf("%s: expected error for short scanline", f)
		}
	}
}

func TestRegisterNilUnregistersSafely(t *testing.T) {
	const custom Format = "test-nil-format"
	Register(custom, func() Writer { return &ppmWriter{} })
	if _, err := NewWriter(custom); err != nil {
		t.Fatalf("NewWriter registered: %v", err)
	}
	Register(custom, nil)
	if _, err := NewWriter(custom); err == nil {
		t.Fatal("expected error after unregistering with nil")
	}
}

func TestNormalizeRGBSourceColormapConvertsToNonRGBSpaces(t *testing.T) {
	t.Parallel()

	// Pure red RGB colormap loaded from external map file.
	rgbMap := &Colormap{
		Maps:      [][]uint8{{255}, {0}, {0}},
		NumColors: 1,
		RGBSource: true,
	}
	yccMap, err := normalizeColormap(rgbMap, ColorSpaceYCbCr, false)
	if err != nil {
		t.Fatalf("YCbCr normalize: %v", err)
	}
	r, g, b := colormapEntryToRGB(yccMap, 0, ColorSpaceYCbCr, false)
	if r < 245 || g > 10 || b > 10 {
		t.Fatalf("YCbCr roundtrip RGB = (%d,%d,%d), want ~(255,0,0)", r, g, b)
	}

	cmykInv, err := normalizeColormap(rgbMap, ColorSpaceCMYK, true)
	if err != nil {
		t.Fatalf("CMYK inverted normalize: %v", err)
	}
	r, g, b = colormapEntryToRGB(cmykInv, 0, ColorSpaceCMYK, true)
	if r != 255 || g != 0 || b != 0 {
		t.Fatalf("Adobe CMYK roundtrip RGB = (%d,%d,%d), want (255,0,0)", r, g, b)
	}
}
