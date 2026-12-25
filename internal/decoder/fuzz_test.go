package decoder

import (
	"bytes"
	"os"
	"testing"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

// FuzzFullDecode tests that full JPEG decoding does not panic on arbitrary input.
func FuzzFullDecode(f *testing.F) {
	// Seed with diverse real JPEG files (baseline, progressive, arithmetic, BG-YCC, CMYK, restart, subsampling).
	seeds := []string{
		testFixture("test_gray.jpg"),
		testFixture("test_color.jpg"),
		testFixture("test_420.jpg"),
		testFixture("behavior/prog_420.jpg"),
		testFixture("behavior/arith_420.jpg"),
		testFixture("behavior/arith_prog_420.jpg"),
		testFixture("behavior/bgycc_420.jpg"),
		testFixture("behavior/cmyk_pillow.jpg"),
		testFixture("behavior/restart_420_r3.jpg"),
		testFixture("behavior/base_411.jpg"),
		testFixture("behavior/rgb_components.jpg"),
	}
	for _, path := range seeds {
		data, err := os.ReadFile(path)
		if err == nil {
			f.Add(data)
		}
	}

	// Also add minimal/invalid seeds
	f.Add([]byte{0xFF, 0xD8, 0xFF, 0xD9})             // SOI + EOI
	f.Add([]byte{0xFF, 0xD8, 0xFF, 0xC0, 0x00, 0x02}) // truncated SOF0
	f.Add([]byte{})                                   // empty
	f.Add([]byte{0x89, 0x50, 0x4E, 0x47})             // PNG header
	f.Add([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x02}) // truncated APP0
	f.Add([]byte{0xFF, 0xD8, 0xFF, 0xDA, 0x00, 0x02}) // truncated SOS

	f.Fuzz(func(t *testing.T, data []byte) {
		dec := New(bytes.NewReader(data))
		_ = dec.SetMaxMemory(1 << 20)

		// ReadHeader should not panic
		if _, _, _, _, err := dec.ReadHeader(); err != nil {
			return
		}

		// StartDecompress should not panic
		if err := dec.StartDecompress(); err != nil {
			return
		}

		// Read scanlines with an appropriately sized row buffer.
		stride := dec.OutputWidth() * dec.OutputComponents()
		if stride > 0 && stride <= 1<<20 {
			scanline := make([]byte, stride)
			for i := 0; i < 64 && dec.OutputScanline() < dec.OutputHeight(); i++ {
				n, err := dec.ReadScanlines([][]byte{scanline})
				if err != nil || n == 0 {
					break
				}
			}
		}

		// Finish should not panic
		_ = dec.FinishDecompress()
	})
}

// FuzzDecodeToRGB tests the convenience DecodeToRGB function.
func FuzzDecodeToRGB(f *testing.F) {
	data, err := os.ReadFile(testFixture("test_gray.jpg"))
	if err == nil {
		f.Add(data)
	}
	f.Add([]byte{0xFF, 0xD8, 0xFF, 0xD9})
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, data []byte) {
		dec := New(bytes.NewReader(data))
		_ = dec.SetMaxMemory(1 << 20)
		if _, _, _, _, err := dec.ReadHeader(); err != nil {
			return
		}
		if dec.ImageWidth()*dec.ImageHeight() > 1<<18 {
			return
		}
		_, _, _, _, _ = DecodeToRGB(bytes.NewReader(data))
	})
}

// TestDecodeToRGBColorFile tests DecodeToRGB with a color JPEG.
func TestDecodeToRGBColorFile(t *testing.T) {
	f, err := os.Open(testFixture("test_color.jpg"))
	if err != nil {
		t.Skip("test_color.jpg not available:", err)
	}
	defer f.Close()

	pixels, w, h, components, err := DecodeToRGB(f)
	if err != nil {
		t.Fatalf("DecodeToRGB color: %v", err)
	}
	expectedLen := w * h * components
	if len(pixels) != expectedLen {
		t.Errorf("pixel data length = %d, want %d", len(pixels), expectedLen)
	}
	if components != 3 {
		t.Errorf("components = %d, want 3", components)
	}
}

// TestDecodeToRGB420File tests DecodeToRGB with a 4:2:0 JPEG.
func TestDecodeToRGB420File(t *testing.T) {
	f, err := os.Open(testFixture("test_420.jpg"))
	if err != nil {
		t.Skip("test_420.jpg not available:", err)
	}
	defer f.Close()

	pixels, w, h, components, err := DecodeToRGB(f)
	if err != nil {
		t.Fatalf("DecodeToRGB 420: %v", err)
	}
	expectedLen := w * h * components
	if len(pixels) != expectedLen {
		t.Errorf("pixel data length = %d, want %d", len(pixels), expectedLen)
	}
}

// TestDecoderOutColorSpace tests the OutColorSpace method.
func TestDecoderOutColorSpace(t *testing.T) {
	f, err := os.Open(testFixture("test_gray.jpg"))
	if err != nil {
		t.Skip("test_gray.jpg not available:", err)
	}
	defer f.Close()

	dec := New(f)
	_, _, _, _, err = dec.ReadHeader()
	if err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}

	cs := dec.OutColorSpace()
	_ = cs // just verify it doesn't panic

	jcs := dec.JPEGColorSpace()
	_ = jcs
}

// TestDecoderReadScanlinesBadState tests ReadScanlines with wrong state.
func TestDecoderReadScanlinesBadState(t *testing.T) {
	dec := New(bytes.NewReader([]byte{0xFF, 0xD8, 0xFF, 0xD9}))
	scanline := make([]byte, 100)
	n, err := dec.ReadScanlines([][]byte{scanline})
	if err == nil {
		t.Error("expected error for ReadScanlines without StartDecompress")
	}
	if n != 0 {
		t.Errorf("n = %d, want 0", n)
	}
}

// TestDecoderFinishWithoutStart tests FinishDecompress without starting.
func TestDecoderFinishWithoutStart(t *testing.T) {
	dec := New(bytes.NewReader([]byte{0xFF, 0xD8, 0xFF, 0xD9}))
	err := dec.FinishDecompress()
	// Should not panic
	_ = err
}

// TestDecoderProgressiveHeader tests that minimal progressive JPEGs can be
// decoded through the internal pipeline.
func TestDecoderProgressiveHeader(t *testing.T) {
	// Build a minimal progressive JPEG (SOF2)
	var buf bytes.Buffer
	buf.Write([]byte{0xFF, 0xD8})
	buf.Write([]byte{0xFF, 0xDB})
	buf.Write([]byte{0x00, 0x43})
	buf.WriteByte(0x00)
	for i := 0; i < 64; i++ {
		buf.WriteByte(0x01)
	}
	buf.Write([]byte{0xFF, 0xC2}) // SOF2 = progressive
	buf.Write([]byte{0x00, 0x0B})
	buf.WriteByte(0x08)
	buf.Write([]byte{0x00, 0x08})
	buf.Write([]byte{0x00, 0x08})
	buf.WriteByte(0x01)
	buf.WriteByte(0x01)
	buf.WriteByte(0x11)
	buf.WriteByte(0x00)
	buf.Write([]byte{0xFF, 0xC4})
	buf.Write([]byte{0x00, 0x14})
	buf.WriteByte(0x00)
	buf.Write([]byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
	buf.Write([]byte{0x00})
	buf.Write([]byte{0xFF, 0xC4})
	buf.Write([]byte{0x00, 0x14})
	buf.WriteByte(0x10)
	buf.Write([]byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
	buf.Write([]byte{0x00})
	buf.Write([]byte{0xFF, 0xDA})
	buf.Write([]byte{0x00, 0x08})
	buf.WriteByte(0x01)
	buf.WriteByte(0x01)
	buf.WriteByte(0x00)
	buf.WriteByte(0x00) // Ss = 0 (DC scan)
	buf.WriteByte(0x00) // Se = 0 (required for progressive DC scan)
	buf.WriteByte(0x00) // Ah = 0, Al = 0
	buf.Write([]byte{0x00, 0x00})
	buf.Write([]byte{0xFF, 0xD9})

	dec := New(bytes.NewReader(buf.Bytes()))
	w, h, comps, _, err := dec.ReadHeader()
	if err != nil {
		t.Fatalf("ReadHeader progressive failed: %v", err)
	}
	if w != 8 || h != 8 || comps != 1 || !dec.IsProgressive() {
		t.Fatalf("progressive header = %dx%d comps=%d progressive=%v, want 8x8 comps=1 progressive=true",
			w, h, comps, dec.IsProgressive())
	}
	if err := dec.StartDecompress(); err != nil {
		t.Fatalf("StartDecompress progressive failed: %v", err)
	}
	row := make([]byte, dec.OutputWidth()*dec.OutputComponents())
	for dec.OutputScanline() < dec.OutputHeight() {
		n, err := dec.ReadScanlines([][]byte{row})
		if err != nil {
			t.Fatalf("ReadScanlines progressive failed: %v", err)
		}
		if n == 0 {
			t.Fatal("ReadScanlines progressive returned 0 before image end")
		}
		for i, sample := range row {
			if sample != 128 {
				t.Fatalf("progressive sample[%d] = %d, want 128", i, sample)
			}
		}
	}
	if err := dec.FinishDecompress(); err != nil {
		t.Fatalf("FinishDecompress progressive failed: %v", err)
	}
}

func TestDecoderProgressiveFixture(t *testing.T) {
	data, err := os.ReadFile(testFixture("test_progressive.jpg"))
	if err != nil {
		t.Skipf("progressive fixture missing: %v", err)
	}

	dec := New(bytes.NewReader(data))
	w, h, comps, _, err := dec.ReadHeader()
	if err != nil {
		t.Fatalf("ReadHeader progressive fixture failed: %v", err)
	}
	if w <= 0 || h <= 0 || comps != 3 || !dec.IsProgressive() {
		t.Fatalf("progressive fixture header = %dx%d comps=%d progressive=%v, want color progressive",
			w, h, comps, dec.IsProgressive())
	}
	if err := dec.StartDecompress(); err != nil {
		t.Fatalf("StartDecompress progressive fixture failed: %v", err)
	}
	row := make([]byte, dec.OutputWidth()*dec.OutputComponents())
	rowsRead := 0
	nonZero := false
	for dec.OutputScanline() < dec.OutputHeight() {
		n, err := dec.ReadScanlines([][]byte{row})
		if err != nil {
			t.Fatalf("ReadScanlines progressive fixture failed: %v", err)
		}
		if n == 0 {
			t.Fatal("ReadScanlines progressive fixture returned 0 before image end")
		}
		rowsRead += n
		for _, sample := range row {
			if sample != 0 {
				nonZero = true
				break
			}
		}
	}
	if rowsRead != dec.OutputHeight() {
		t.Fatalf("progressive fixture rows=%d, want %d", rowsRead, dec.OutputHeight())
	}
	if !nonZero {
		t.Fatal("progressive fixture decoded all-zero pixels")
	}
	if err := dec.FinishDecompress(); err != nil {
		t.Fatalf("FinishDecompress progressive fixture failed: %v", err)
	}
}

func tinyArithmeticJPEG(tableSelector byte) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0xFF, 0xD8})
	buf.Write([]byte{0xFF, 0xDB})
	buf.Write([]byte{0x00, 0x43})
	buf.WriteByte(0x00)
	for i := 0; i < 64; i++ {
		buf.WriteByte(0x01)
	}
	buf.Write([]byte{0xFF, 0xC9}) // SOF9 = arithmetic
	buf.Write([]byte{0x00, 0x0B})
	buf.WriteByte(0x08)
	buf.Write([]byte{0x00, 0x08})
	buf.Write([]byte{0x00, 0x08})
	buf.WriteByte(0x01)
	buf.WriteByte(0x01)
	buf.WriteByte(0x11)
	buf.WriteByte(0x00)
	buf.Write([]byte{0xFF, 0xDA})
	buf.Write([]byte{0x00, 0x08})
	buf.WriteByte(0x01)
	buf.WriteByte(0x01)
	buf.WriteByte(tableSelector)
	buf.WriteByte(0x00)
	buf.WriteByte(0x3F)
	buf.WriteByte(0x00)
	buf.Write([]byte{0x00, 0x00})
	buf.Write([]byte{0xFF, 0xD9})
	return buf.Bytes()
}

// TestDecoderArithmeticSequential tests baseline sequential arithmetic JPEG.
func TestDecoderArithmeticSequential(t *testing.T) {
	dec := New(bytes.NewReader(tinyArithmeticJPEG(0x00)))
	w, h, comps, _, err := dec.ReadHeader()
	if err != nil {
		t.Fatalf("ReadHeader arithmetic failed: %v", err)
	}
	if w != 8 || h != 8 || comps != 1 || !dec.IsArithmetic() {
		t.Fatalf("arithmetic header width=%d height=%d comps=%d arithmetic=%v, want 8/8/1/true",
			w, h, comps, dec.IsArithmetic())
	}
	if err := dec.StartDecompress(); err != nil {
		t.Fatalf("StartDecompress arithmetic failed: %v", err)
	}
	row := make([]byte, dec.OutputWidth()*dec.OutputComponents())
	for dec.OutputScanline() < dec.OutputHeight() {
		n, err := dec.ReadScanlines([][]byte{row})
		if err != nil {
			t.Fatalf("ReadScanlines arithmetic failed: %v", err)
		}
		if n == 0 {
			t.Fatal("ReadScanlines arithmetic returned 0 before image end")
		}
		for i, sample := range row {
			if sample != 128 {
				t.Fatalf("arithmetic sample[%d] = %d, want 128", i, sample)
			}
		}
	}
	if err := dec.FinishDecompress(); err != nil {
		t.Fatalf("FinishDecompress arithmetic failed: %v", err)
	}
}

func TestDecoderArithmeticSequentialHighTableSelector(t *testing.T) {
	dec := New(bytes.NewReader(tinyArithmeticJPEG(0xFF)))
	if _, _, _, _, err := dec.ReadHeader(); err != nil {
		t.Fatalf("ReadHeader arithmetic table 15 failed: %v", err)
	}
	if err := dec.StartDecompress(); err != nil {
		t.Fatalf("StartDecompress arithmetic table 15 failed: %v", err)
	}
	row := make([]byte, dec.OutputWidth()*dec.OutputComponents())
	for dec.OutputScanline() < dec.OutputHeight() {
		if n, err := dec.ReadScanlines([][]byte{row}); err != nil || n != 1 {
			t.Fatalf("ReadScanlines arithmetic table 15 n=%d err=%v, want 1 nil", n, err)
		}
		for i, sample := range row {
			if sample != 128 {
				t.Fatalf("arithmetic table 15 sample[%d] = %d, want 128", i, sample)
			}
		}
	}
	if err := dec.FinishDecompress(); err != nil {
		t.Fatalf("FinishDecompress arithmetic table 15 failed: %v", err)
	}
}

// TestDecodeWithIDCTMethods tests decoding with different IDCT methods.
func TestDecodeWithIDCTMethods(t *testing.T) {
	methods := []struct {
		name   string
		method domain.IDCTMethod
	}{
		{"slow", domain.IDCTISlow},
		{"fast", domain.IDCTIFast},
		{"float", domain.IDCTFloat},
		{"unknown", domain.IDCTMethod(99)},
	}

	for _, tc := range methods {
		t.Run(tc.name, func(t *testing.T) {
			f, err := os.Open(testFixture("test_gray.jpg"))
			if err != nil {
				t.Skip("test_gray.jpg not available:", err)
			}
			defer f.Close()

			dec := New(f)
			dec.SetIDCTMethod(tc.method)

			w, h, _, _, err := dec.ReadHeader()
			if err != nil {
				t.Fatalf("ReadHeader: %v", err)
			}

			if err := dec.StartDecompress(); err != nil {
				t.Fatalf("StartDecompress: %v", err)
			}

			scanline := make([]byte, w*dec.OutputComponents())
			rowsRead := 0
			for rowsRead < h {
				n, err := dec.ReadScanlines([][]byte{scanline})
				if err != nil {
					t.Fatalf("ReadScanlines: %v", err)
				}
				if n == 0 {
					break
				}
				rowsRead += n
			}

			if rowsRead != h {
				t.Errorf("read %d rows, want %d", rowsRead, h)
			}

			dec.FinishDecompress()
		})
	}
}

// TestDecodeColorWithIDCTMethods tests color JPEG decoding with different IDCT methods.
func TestDecodeColorWithIDCTMethods(t *testing.T) {
	methods := []struct {
		name   string
		method domain.IDCTMethod
	}{
		{"slow", domain.IDCTISlow},
		{"fast", domain.IDCTIFast},
		{"float", domain.IDCTFloat},
	}

	for _, tc := range methods {
		t.Run(tc.name, func(t *testing.T) {
			f, err := os.Open(testFixture("test_color.jpg"))
			if err != nil {
				t.Skip("test_color.jpg not available:", err)
			}
			defer f.Close()

			dec := New(f)
			dec.SetIDCTMethod(tc.method)

			w, h, _, _, err := dec.ReadHeader()
			if err != nil {
				t.Fatalf("ReadHeader: %v", err)
			}

			if err := dec.StartDecompress(); err != nil {
				t.Fatalf("StartDecompress: %v", err)
			}

			scanline := make([]byte, w*dec.OutputComponents())
			rowsRead := 0
			for rowsRead < h {
				n, err := dec.ReadScanlines([][]byte{scanline})
				if err != nil {
					t.Fatalf("ReadScanlines: %v", err)
				}
				if n == 0 {
					break
				}
				rowsRead += n
			}

			if rowsRead != h {
				t.Errorf("read %d rows, want %d", rowsRead, h)
			}

			dec.FinishDecompress()
		})
	}
}

// TestDecode420WithIDCTMethods tests 4:2:0 JPEG decoding with different IDCT methods.
func TestDecode420WithIDCTMethods(t *testing.T) {
	methods := []struct {
		name   string
		method domain.IDCTMethod
	}{
		{"slow", domain.IDCTISlow},
		{"fast", domain.IDCTIFast},
		{"float", domain.IDCTFloat},
	}

	for _, tc := range methods {
		t.Run(tc.name, func(t *testing.T) {
			f, err := os.Open(testFixture("test_420.jpg"))
			if err != nil {
				t.Skip("test_420.jpg not available:", err)
			}
			defer f.Close()

			dec := New(f)
			dec.SetIDCTMethod(tc.method)

			w, h, _, _, err := dec.ReadHeader()
			if err != nil {
				t.Fatalf("ReadHeader: %v", err)
			}

			if err := dec.StartDecompress(); err != nil {
				t.Fatalf("StartDecompress: %v", err)
			}

			scanline := make([]byte, w*dec.OutputComponents())
			rowsRead := 0
			for rowsRead < h {
				n, err := dec.ReadScanlines([][]byte{scanline})
				if err != nil {
					t.Fatalf("ReadScanlines: %v", err)
				}
				if n == 0 {
					break
				}
				rowsRead += n
			}

			if rowsRead != h {
				t.Errorf("read %d rows, want %d", rowsRead, h)
			}

			dec.FinishDecompress()
		})
	}
}
