package decoder

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/dh-kam/djpeg-go/internal/domain"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

func buildMinimalDHT(classAndID byte, codeLens [16]byte, vals []byte) []byte {
	var b bytes.Buffer
	length := 2 + 1 + 16 + len(vals)
	b.Write([]byte{0xFF, 0xC4, byte(length >> 8), byte(length)})
	b.WriteByte(classAndID)
	b.Write(codeLens[:])
	b.Write(vals)
	return b.Bytes()
}

func buildMinimalDQT(id byte, val byte) []byte {
	var b bytes.Buffer
	b.Write([]byte{0xFF, 0xDB, 0x00, 0x43, id})
	for i := 0; i < 64; i++ {
		b.WriteByte(val)
	}
	return b.Bytes()
}

func TestReadScanDataStopsAtEOIWithoutDrainingTrailingGarbage(t *testing.T) {
	base := loadTestJPEG("gray_8x8.jpg")
	if base == nil {
		t.Skip("gray_8x8.jpg missing")
	}
	// Append 2 MiB of trailing garbage after EOI.
	withTail := make([]byte, len(base)+2<<20)
	copy(withTail, base)

	dec := New(bytes.NewReader(withTail))
	if err := dec.SetMaxMemory(64 << 10); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := dec.ReadHeader(); err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}
	if err := dec.StartDecompress(); err != nil {
		t.Fatalf("StartDecompress should ignore trailing garbage beyond EOI: %v", err)
	}
	row := make([]byte, dec.OutputWidth()*dec.OutputComponents())
	for dec.OutputScanline() < dec.OutputHeight() {
		if _, err := dec.ReadScanlines([][]byte{row}); err != nil {
			t.Fatalf("ReadScanlines: %v", err)
		}
	}
	if err := dec.FinishDecompress(); err != nil {
		t.Fatalf("FinishDecompress: %v", err)
	}
}

func TestReadScanDataHandlesFillBytesBeforeEOI(t *testing.T) {
	// Stream: 0x12, 0x34, 0xFF, 0xFF, 0xFF, 0xD9 (EOI)
	raw := []byte{0x12, 0x34, 0xFF, 0xFF, 0xFF, 0xD9, 0xAA, 0xBB}
	dec := New(bytes.NewReader(raw))
	if err := dec.readScanData(); err != nil {
		t.Fatalf("readScanData: %v", err)
	}
	if !bytes.Equal(dec.scanData, []byte{0x12, 0x34}) {
		t.Fatalf("scanData = %x, want 1234", dec.scanData)
	}
	if dec.p.UnreadMarker() != marker.M_EOI {
		t.Fatalf("UnreadMarker = 0x%x, want 0x%x", dec.p.UnreadMarker(), marker.M_EOI)
	}
}

func TestNonInterleavedSequentialMultiScanDecodesAllComponents(t *testing.T) {
	// 8x8 3-component YCbCr baseline JPEG with 3 separate non-interleaved SOS scans.
	// DC Huffman: symbol 0 -> "0" (1-bit); AC Huffman: symbol 0x00 (EOB) -> "0" (1-bit).
	// Wait: also include symbol 5 ("10") so we can encode non-zero DC in Y/Cb/Cr.
	var dcLens [16]byte
	dcLens[0] = 1 // 1-bit: 0 -> sym 0
	dcLens[1] = 1 // 2-bit: 10 -> sym 6 (range 32..63 -> +63 shifts DC by +63*1/8 ~ +8, or sym 9 for +511 -> +64)
	var acLens [16]byte
	acLens[0] = 1 // 1-bit: 0 -> EOB (0x00)

	// Encode one 8x8 block: DC sym=9 (bits 10) + 9 bits all 1s (111111111 = +511 -> +64 sample delta), AC EOB (0)
	// Bits: 10 111111111 0 = 1011_1111 1110_0000 = 0xBF, 0xE0
	// Zero block: DC sym=0 (0), AC EOB (0) -> 0x00.
	var buf bytes.Buffer
	buf.Write([]byte{0xFF, 0xD8})
	buf.Write(buildMinimalDQT(0, 1))
	// SOF0 8x8 3 comps (1x1 each), IDs 1, 2, 3 -> YCbCr
	buf.Write([]byte{0xFF, 0xC0, 0x00, 0x11, 0x08, 0x00, 0x08, 0x00, 0x08, 0x03})
	buf.Write([]byte{1, 0x11, 0, 2, 0x11, 0, 3, 0x11, 0})
	buf.Write(buildMinimalDHT(0x00, dcLens, []byte{0, 9}))
	buf.Write(buildMinimalDHT(0x10, acLens, []byte{0}))
	// Scan 1: comp 1 (Y) = 0 (128)
	buf.Write([]byte{0xFF, 0xDA, 0x00, 0x08, 0x01, 0x01, 0x00, 0x00, 0x3F, 0x00})
	buf.Write([]byte{0x00})
	// Scan 2: comp 2 (Cb) = 0 (128)
	buf.Write([]byte{0xFF, 0xDA, 0x00, 0x08, 0x01, 0x02, 0x00, 0x00, 0x3F, 0x00})
	buf.Write([]byte{0x00})
	// Scan 3: comp 3 (Cr) = +511 -> +64 -> Cr=192 (reddish tint; NOT green!)
	buf.Write([]byte{0xFF, 0xDA, 0x00, 0x08, 0x01, 0x03, 0x00, 0x00, 0x3F, 0x00})
	buf.Write([]byte{0xBF, 0xE0})
	buf.Write([]byte{0xFF, 0xD9})

	// Test Scanlines decode
	dec := New(bytes.NewReader(buf.Bytes()))
	if _, _, _, _, err := dec.ReadHeader(); err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}
	if !dec.HasMultipleScans() || dec.IsProgressive() {
		t.Fatalf("expected non-progressive multi-scan, got multi=%v prog=%v", dec.HasMultipleScans(), dec.IsProgressive())
	}
	if err := dec.StartDecompress(); err != nil {
		t.Fatalf("StartDecompress: %v", err)
	}
	row := make([]byte, 8*3)
	if n, err := dec.ReadScanlines([][]byte{row}); err != nil || n != 1 {
		t.Fatalf("ReadScanlines: n=%d err=%v", n, err)
	}
	// Y=128, Cb=128, Cr=192 -> R should be ~218 (> 180), G ~82 (< 120), B ~128.
	r, g, b := row[0], row[1], row[2]
	if !(r > 180 && g < 120 && b >= 120 && b <= 136) {
		t.Fatalf("multi-scan sequential RGB=(%d,%d,%d), expected reddish (R>180, G<120, B~128)", r, g, b)
	}

	// Test ReadCoefficients on multi-scan sequential
	dec2 := New(bytes.NewReader(buf.Bytes()))
	if _, _, _, _, err := dec2.ReadHeader(); err != nil {
		t.Fatalf("ReadHeader2: %v", err)
	}
	coefs, err := dec2.ReadCoefficients()
	if err != nil {
		t.Fatalf("ReadCoefficients: %v", err)
	}
	if len(coefs) != 3 || coefs[2].Blocks[0][0] != 511 {
		t.Fatalf("expected component 2 DC=511, got len=%d dc=%d", len(coefs), coefs[2].Blocks[0][0])
	}
}

func TestSingleComponentVSamp2DecodesAllRows(t *testing.T) {
	// 16x16 single-component grayscale with HSamp=2, VSamp=2 (4 blocks, 2 block rows).
	var dcLens [16]byte
	dcLens[0] = 1
	var acLens [16]byte
	acLens[0] = 1

	var buf bytes.Buffer
	buf.Write([]byte{0xFF, 0xD8})
	buf.Write(buildMinimalDQT(0, 1))
	// SOF0 16x16, 1 comp, samp=0x22 (2x2)
	buf.Write([]byte{0xFF, 0xC0, 0x00, 0x0B, 0x08, 0x00, 0x10, 0x00, 0x10, 0x01, 0x01, 0x22, 0x00})
	buf.Write(buildMinimalDHT(0x00, dcLens, []byte{0}))
	buf.Write(buildMinimalDHT(0x10, acLens, []byte{0}))
	buf.Write([]byte{0xFF, 0xDA, 0x00, 0x08, 0x01, 0x01, 0x00, 0x00, 0x3F, 0x00})
	buf.Write([]byte{0x00, 0x00})
	buf.Write([]byte{0xFF, 0xD9})

	// Scanline mode
	dec := New(bytes.NewReader(buf.Bytes()))
	if _, _, _, _, err := dec.ReadHeader(); err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}
	if err := dec.StartDecompress(); err != nil {
		t.Fatalf("StartDecompress: %v", err)
	}
	if !dec.streaming {
		t.Fatalf("expected streaming mode for single-component sequential JPEG")
	}
	if len(dec.planeHeights) == 0 || dec.planeHeights[0] < 16 {
		t.Fatalf("planeHeights[0] = %v, want >= 16", dec.planeHeights)
	}
	if len(dec.componentBuf[0]) != 8 {
		t.Fatalf("streaming componentBuf[0] rows = %d, want 8 (1 MCU row)", len(dec.componentBuf[0]))
	}
	row := make([]byte, 16)
	for y := 0; y < 16; y++ {
		if n, err := dec.ReadScanlines([][]byte{row}); err != nil || n != 1 {
			t.Fatalf("row %d: n=%d err=%v", y, n, err)
		}
	}

	// RawData mode
	decRaw := New(bytes.NewReader(buf.Bytes()))
	if _, _, _, _, err := decRaw.ReadHeader(); err != nil {
		t.Fatalf("ReadHeader raw: %v", err)
	}
	decRaw.SetRawDataOut(true)
	if err := decRaw.StartDecompress(); err != nil {
		t.Fatalf("StartDecompress raw: %v", err)
	}
	raw, err := decRaw.ReadRawData()
	if err != nil {
		t.Fatalf("ReadRawData: %v", err)
	}
	if len(raw) != 1 || raw[0].Height != 16 {
		t.Fatalf("raw height = %d, want 16", raw[0].Height)
	}
}

func TestArithmeticRestartConsumesRSTMarkersAndEOFMarker(t *testing.T) {
	// 16x8 arithmetic sequential grayscale with DRI=1 (2 MCUs separated by RST0).
	var buf bytes.Buffer
	buf.Write([]byte{0xFF, 0xD8})
	buf.Write(buildMinimalDQT(0, 1))
	buf.Write([]byte{0xFF, 0xC9, 0x00, 0x0B, 0x08, 0x00, 0x08, 0x00, 0x10, 0x01, 0x01, 0x11, 0x00})
	buf.Write([]byte{0xFF, 0xDD, 0x00, 0x04, 0x00, 0x01}) // DRI = 1
	buf.Write([]byte{0xFF, 0xDA, 0x00, 0x08, 0x01, 0x01, 0x00, 0x00, 0x3F, 0x00})
	// MCU 0 entropy bytes (all zero), RST0, MCU 1 entropy bytes (all zero), trailing 0xFF at EOF
	buf.Write([]byte{0x00, 0x00, 0xFF, 0xD0, 0x00, 0x00})
	buf.Write([]byte{0xFF, 0xD9})

	dec := New(bytes.NewReader(buf.Bytes()))
	if _, _, _, _, err := dec.ReadHeader(); err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}
	if err := dec.StartDecompress(); err != nil {
		t.Fatalf("StartDecompress: %v", err)
	}
	row := make([]byte, 16)
	for y := 0; y < 8; y++ {
		if n, err := dec.ReadScanlines([][]byte{row}); err != nil || n != 1 {
			t.Fatalf("row %d: n=%d err=%v", y, n, err)
		}
		for x, v := range row {
			if v != 128 {
				t.Fatalf("pixel (%d,%d) = %d, want 128", x, y, v)
			}
		}
	}

	// Verify nextByte sets M_EOI on EOF so trailing 0xFF is not misinterpreted as 0xFF 0x00.
	a := &arithmeticDecoder{scanCursor: scanCursor{segment: []byte{0xFF}}}
	_ = a.nextByte()
	_ = a.nextByte()
	if a.unreadMarker != marker.M_EOI {
		t.Fatalf("unreadMarker on EOF = 0x%x, want M_EOI", a.unreadMarker)
	}
}

func TestStartDecompressFailureAndReleaseGuardState(t *testing.T) {
	base := loadTestJPEG("test_color.jpg")
	if base == nil {
		t.Skip("test_color.jpg missing")
	}

	// 1. Setup failure (memory limit hit during component buffer allocation) leaves state clean.
	dec := New(bytes.NewReader(base))
	if _, _, _, _, err := dec.ReadHeader(); err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}
	// Tight limit enough for scanData, too small for component buffers.
	if err := dec.SetMaxMemory(int64(len(base)) + 64); err != nil {
		t.Fatal(err)
	}
	if err := dec.StartDecompress(); !errors.Is(err, ErrMemoryLimitExceeded) {
		t.Fatalf("StartDecompress err = %v, want ErrMemoryLimitExceeded", err)
	}
	if _, err := dec.ReadScanlines([][]byte{make([]byte, 16)}); !errors.Is(err, marker.ErrBadState) {
		t.Fatalf("ReadScanlines after failed StartDecompress err = %v, want ErrBadState", err)
	}

	// 2. Double StartDecompress and ReadScanlines after ReleaseDecodeBuffers return ErrBadState.
	dec2 := New(bytes.NewReader(base))
	if _, _, _, _, err := dec2.ReadHeader(); err != nil {
		t.Fatalf("ReadHeader2: %v", err)
	}
	if err := dec2.StartDecompress(); err != nil {
		t.Fatalf("StartDecompress2: %v", err)
	}
	if err := dec2.StartDecompress(); !errors.Is(err, marker.ErrBadState) {
		t.Fatalf("second StartDecompress err = %v, want ErrBadState", err)
	}
	dec2.ReleaseDecodeBuffers()
	if _, err := dec2.ReadScanlines([][]byte{make([]byte, 16)}); !errors.Is(err, marker.ErrBadState) {
		t.Fatalf("ReadScanlines after ReleaseDecodeBuffers err = %v, want ErrBadState", err)
	}
}

func TestColorSpaceAutoResetAndPrecedence(t *testing.T) {
	base := loadTestJPEG("test_color.jpg")
	if base == nil {
		t.Skip("test_color.jpg missing")
	}
	dec := New(bytes.NewReader(base))
	if _, _, _, _, err := dec.ReadHeader(); err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}
	origIn := dec.JPEGColorSpace()
	origOut := dec.OutColorSpace()

	if err := dec.SetOutputColorSpace(domain.CSGrayScale); err != nil {
		t.Fatal(err)
	}
	// Setting input color space must not clobber explicit output color space.
	if err := dec.SetInputColorSpace(domain.CSRGB); err != nil {
		t.Fatal(err)
	}
	if dec.OutColorSpace() != domain.CSGrayScale {
		t.Fatalf("OutColorSpace = %v, want CSGrayScale", dec.OutColorSpace())
	}
	// Resetting both to auto (CSUnknown) restores header-inferred defaults.
	if err := dec.SetInputColorSpace(domain.CSUnknown); err != nil {
		t.Fatal(err)
	}
	if err := dec.SetOutputColorSpace(domain.CSUnknown); err != nil {
		t.Fatal(err)
	}
	if dec.JPEGColorSpace() != origIn || dec.OutColorSpace() != origOut {
		t.Fatalf("after auto reset: in=%v out=%v, want in=%v out=%v", dec.JPEGColorSpace(), dec.OutColorSpace(), origIn, origOut)
	}
}

func TestSetMaxMemoryLimitsSavedMarkers(t *testing.T) {
	var buf bytes.Buffer
	buf.Write([]byte{0xFF, 0xD8})
	// 512-byte COM marker
	payload := bytes.Repeat([]byte{'A'}, 512)
	l := len(payload) + 2
	buf.Write([]byte{0xFF, 0xFE, byte(l >> 8), byte(l)})
	buf.Write(payload)
	buf.Write([]byte{0xFF, 0xD9})

	dec := New(bytes.NewReader(buf.Bytes()))
	if err := dec.SetMaxMemory(128); err != nil {
		t.Fatal(err)
	}
	if err := dec.SaveMarkers(marker.M_COM, 1024); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := dec.ReadHeader(); !errors.Is(err, marker.ErrMarkerLimit) {
		t.Fatalf("ReadHeader err = %v, want ErrMarkerLimit", err)
	}
}

func TestProgressiveDCRefineDoesNotRequireDCHuffTable(t *testing.T) {
	// Progressive grayscale with Scan 1 (DC first, Ah=0, Al=1) using DHT 0,
	// followed by Scan 2 (DC refine, Ah=1, Al=0) referencing undefined DHT slot 3.
	var dcLens [16]byte
	dcLens[0] = 1
	var buf bytes.Buffer
	buf.Write([]byte{0xFF, 0xD8})
	buf.Write(buildMinimalDQT(0, 1))
	buf.Write([]byte{0xFF, 0xC2, 0x00, 0x0B, 0x08, 0x00, 0x08, 0x00, 0x08, 0x01, 0x01, 0x11, 0x00})
	buf.Write(buildMinimalDHT(0x00, dcLens, []byte{0}))
	// Scan 1: Ss=0, Se=0, Ah=0, Al=1, DC tbl 0
	buf.Write([]byte{0xFF, 0xDA, 0x00, 0x08, 0x01, 0x01, 0x00, 0x00, 0x00, 0x01})
	buf.Write([]byte{0x00})
	// Scan 2: Ss=0, Se=0, Ah=1, Al=0, DC tbl 3 (undefined, must not be needed!)
	buf.Write([]byte{0xFF, 0xDA, 0x00, 0x08, 0x01, 0x01, 0x30, 0x00, 0x00, 0x10})
	buf.Write([]byte{0x00})
	buf.Write([]byte{0xFF, 0xD9})

	dec := New(bytes.NewReader(buf.Bytes()))
	if _, _, _, _, err := dec.ReadHeader(); err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}
	if err := dec.StartDecompress(); err != nil {
		t.Fatalf("StartDecompress progressive DC refine failed: %v", err)
	}
}

func TestFinishDecompressEOFResetsState(t *testing.T) {
	// Truncated JPEG right before EOI.
	base := loadTestJPEG("gray_8x8.jpg")
	if base == nil {
		t.Skip("gray_8x8.jpg missing")
	}
	trunc := base[:len(base)-2] // strip EOI
	dec := New(bytes.NewReader(trunc))
	if _, _, _, _, err := dec.ReadHeader(); err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}
	if err := dec.StartDecompress(); err != nil {
		t.Fatalf("StartDecompress: %v", err)
	}
	row := make([]byte, dec.OutputWidth()*dec.OutputComponents())
	for dec.OutputScanline() < dec.OutputHeight() {
		if _, err := dec.ReadScanlines([][]byte{row}); err != nil {
			t.Fatalf("ReadScanlines: %v", err)
		}
	}
	if err := dec.FinishDecompress(); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("FinishDecompress: %v", err)
	}
	if dec.p.State() != parserStateStart {
		t.Fatalf("State = %d, want parserStateStart (%d)", dec.p.State(), parserStateStart)
	}
}
