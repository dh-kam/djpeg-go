package marker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"testing"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

type chunkedReader struct {
	data  []byte
	pos   int
	chunk int
}

func (r *chunkedReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := r.chunk
	if n > len(p) {
		n = len(p)
	}
	if r.pos+n > len(r.data) {
		n = len(r.data) - r.pos
	}
	copy(p, r.data[r.pos:r.pos+n])
	r.pos += n
	return n, nil
}

func TestHardeningMarkerLengthUnderflow(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{"DAC_len_0", []byte{0xFF, M_SOI, 0xFF, M_DAC, 0x00, 0x00, 0xFF, M_EOI}},
		{"DAC_len_1", []byte{0xFF, M_SOI, 0xFF, M_DAC, 0x00, 0x01, 0xFF, M_EOI}},
		{"DAC_len_odd_3", []byte{0xFF, M_SOI, 0xFF, M_DAC, 0x00, 0x03, 0x00, 0x01, 0xFF, M_EOI}},
		{"DHT_len_0", []byte{0xFF, M_SOI, 0xFF, M_DHT, 0x00, 0x00, 0xFF, M_EOI}},
		{"DHT_len_1", []byte{0xFF, M_SOI, 0xFF, M_DHT, 0x00, 0x01, 0xFF, M_EOI}},
		{"DQT_len_0", []byte{0xFF, M_SOI, 0xFF, M_DQT, 0x00, 0x00, 0xFF, M_EOI}},
		{"DQT_len_1", []byte{0xFF, M_SOI, 0xFF, M_DQT, 0x00, 0x01, 0xFF, M_EOI}},
		{"DQT_16bit_odd_remainder", []byte{0xFF, M_SOI, 0xFF, M_DQT, 0x00, 0x06, 0x10, 0x00, 0x01, 0x00, 0xFF, M_EOI}},
		{"APP0_len_1", []byte{0xFF, M_SOI, 0xFF, M_APP0, 0x00, 0x01, 0xFF, M_EOI}},
		{"APP14_len_0", []byte{0xFF, M_SOI, 0xFF, M_APP14, 0x00, 0x00, 0xFF, M_EOI}},
		{"APP1_len_1_skip", []byte{0xFF, M_SOI, 0xFF, M_APP1, 0x00, 0x01, 0xFF, M_EOI}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := NewDecompressor()
			d.SetSource(bytes.NewReader(tc.data))
			_, err := d.ReadHeader(false)
			if !errors.Is(err, ErrBadLength) {
				t.Fatalf("err = %v, want ErrBadLength", err)
			}
		})
	}
}

func TestHardeningSaveMarkerLengthLessThanTwoAndChunkedRead(t *testing.T) {
	// Saved APP0/APP14 with length < 2 must return ErrBadLength, not nil-deref panic.
	for _, m := range []byte{M_APP0, M_APP14, M_COM} {
		data := []byte{0xFF, M_SOI, 0xFF, m, 0x00, 0x01, 0xFF, M_EOI}
		d := NewDecompressor()
		d.SaveMarkers(int(m), 64)
		d.SetSource(bytes.NewReader(data))
		_, err := d.ReadHeader(false)
		if !errors.Is(err, ErrBadLength) {
			t.Fatalf("marker 0x%02X: err = %v, want ErrBadLength", m, err)
		}
	}

	// Chunked reader returning 3 bytes at a time must preserve exact payload without panicking.
	payload := bytes.Repeat([]byte("ABCDEFGH"), 10) // 80 bytes
	var buf bytes.Buffer
	buf.Write([]byte{0xFF, M_SOI, 0xFF, M_COM})
	buf.WriteByte(byte((len(payload) + 2) >> 8))
	buf.WriteByte(byte((len(payload) + 2) & 0xFF))
	buf.Write(payload)
	buf.Write([]byte{0xFF, M_EOI})

	d := NewDecompressor()
	d.SaveMarkers(M_COM, 1024)
	d.SetSource(&chunkedReader{data: buf.Bytes(), chunk: 3})
	// ReadHeader(false) resets MarkerList on tables-only EOI; use ConsumeInput to inspect markers first.
	d.GlobalState = DStateInHeader
	resetInputController(d)
	ret, err := d.inputCtl.ConsumeInput(d)
	if err != nil || ret != JPEGReachedEOI {
		t.Fatalf("ConsumeInput = (%d, %v), want (EOI, nil)", ret, err)
	}
	if d.MarkerList == nil || !bytes.Equal(d.MarkerList.Data, payload) {
		t.Fatalf("saved marker mismatch: got %v", d.MarkerList)
	}
}

func TestHardeningSaveMarkerLimit(t *testing.T) {
	var buf bytes.Buffer
	buf.Write([]byte{0xFF, M_SOI})
	for i := 0; i < 20; i++ {
		buf.Write([]byte{0xFF, M_COM, 0x00, 0x12}) // 16 bytes payload
		buf.Write(bytes.Repeat([]byte{'x'}, 16))
	}
	buf.Write([]byte{0xFF, M_EOI})

	d := NewDecompressor()
	d.MaxMarkerBytes = 256
	d.SaveMarkers(M_COM, 1024)
	d.SetSource(bytes.NewReader(buf.Bytes()))
	_, err := d.ReadHeader(false)
	if !errors.Is(err, ErrMarkerLimit) {
		t.Fatalf("err = %v, want ErrMarkerLimit", err)
	}
}

func TestHardeningBadTableSelectorsAndProgression(t *testing.T) {
	// SOF with QuantTblNo = 7 -> ErrBadDQTIndex
	sofBadQ := []byte{
		0xFF, M_SOI,
		0xFF, M_SOF0, 0x00, 0x0B, 0x08, 0x00, 0x08, 0x00, 0x08, 0x01, 0x01, 0x11, 0x07,
		0xFF, M_EOI,
	}
	d := NewDecompressor()
	d.SetSource(bytes.NewReader(sofBadQ))
	if _, err := d.ReadHeader(true); !errors.Is(err, ErrBadDQTIndex) {
		t.Fatalf("bad QuantTblNo: err = %v, want ErrBadDQTIndex", err)
	}

	// SOS with Huffman DCTblNo = 5 -> ErrBadDHTIndex
	sosBadHuff := []byte{
		0xFF, M_SOI,
		0xFF, M_SOF0, 0x00, 0x0B, 0x08, 0x00, 0x08, 0x00, 0x08, 0x01, 0x01, 0x11, 0x00,
		0xFF, M_SOS, 0x00, 0x08, 0x01, 0x01, 0x50, 0x00, 0x3F, 0x00,
		0xFF, M_EOI,
	}
	d = NewDecompressor()
	d.SetSource(bytes.NewReader(sosBadHuff))
	if _, err := d.ReadHeader(true); !errors.Is(err, ErrBadDHTIndex) {
		t.Fatalf("bad Huffman selector: err = %v, want ErrBadDHTIndex", err)
	}

	// Progressive SOS with Se = 200 -> ErrBadProgression in StartInputPass
	progBadSe := []byte{
		0xFF, M_SOI,
		0xFF, M_DQT, 0x00, 0x43, 0x00,
	}
	progBadSe = append(progBadSe, bytes.Repeat([]byte{1}, 64)...)
	progBadSe = append(progBadSe,
		0xFF, M_SOF2, 0x00, 0x0B, 0x08, 0x00, 0x08, 0x00, 0x08, 0x01, 0x01, 0x11, 0x00,
		0xFF, M_SOS, 0x00, 0x08, 0x01, 0x01, 0x00, 0x01, 0xC8, 0x00, // Ss=1, Se=200
		0xFF, M_EOI,
	)
	d = NewDecompressor()
	d.SetSource(bytes.NewReader(progBadSe))
	if _, err := d.ReadHeader(true); err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}
	if err := d.StartInputPass(); !errors.Is(err, ErrBadProgression) {
		t.Fatalf("StartInputPass bad Se: err = %v, want ErrBadProgression", err)
	}
}

func TestHardeningResetAndCoreDimensionsAndBGRGB(t *testing.T) {
	// Reset clears NumComponents so Component/CalcOutputDimensions never panic.
	d := NewDecompressor()
	d.NumComponents = 3
	d.CompInfo = make([]ComponentInfo, 3)
	d.Reset()
	if d.Component(0) != nil {
		t.Fatal("expected nil component after Reset")
	}
	CalcOutputDimensions(d) // must not panic

	// Scale > 16/8 clamps to 16/8 instead of falling back to 1:1 or stale values.
	d.ImageWidth = 80
	d.ImageHeight = 64
	d.BlockSize = 8
	d.ScaleNum = 24
	d.ScaleDenom = 8
	CalcOutputDimensions(d)
	if d.OutputWidth != 160 || d.OutputHeight != 128 || d.MinDCTHScaledSize != 16 {
		t.Fatalf("clamped scale dims = %dx%d (dct=%d), want 160x128 (dct=16)",
			d.OutputWidth, d.OutputHeight, d.MinDCTHScaledSize)
	}
	// Overflow-huge ScaleNum/ScaleDenom must not wrap negative.
	d.ScaleNum = math.MaxUint
	d.ScaleDenom = 1
	CalcOutputDimensions(d)
	if d.MinDCTHScaledSize != 16 {
		t.Fatalf("huge ScaleNum dct=%d, want 16", d.MinDCTHScaledSize)
	}

	// BG-RGB ('r','g','b') defaults OutColorSpace to CSBGRGB.
	d2 := NewDecompressor()
	d2.NumComponents = 3
	d2.CompInfo = []ComponentInfo{
		{ComponentID: 'r'}, {ComponentID: 'g'}, {ComponentID: 'b'},
	}
	defaultDecompressParms(d2)
	if d2.JPEGColorSpace != domain.CSBGRGB || d2.OutColorSpace != domain.CSBGRGB {
		t.Fatalf("BG-RGB parms = (%v, %v), want (CSBGRGB, CSBGRGB)", d2.JPEGColorSpace, d2.OutColorSpace)
	}

	// Nil source & nil SetMarkerProcessor must not panic.
	d3 := NewDecompressor()
	d3.SetMarkerProcessor(M_COM, nil)
	d3.SetMarkerDataProcessor(M_APP0, nil)
	if _, err := d3.ReadHeader(true); !errors.Is(err, ErrBadState) {
		t.Fatalf("nil Src ReadHeader err = %v, want ErrBadState", err)
	}
}

func TestHardeningUnsupportedMarkersAndReserved(t *testing.T) {
	for _, tc := range []struct {
		name string
		code byte
		want error
	}{
		{"DHP", M_DHP, ErrSOFUnsupported},
		{"EXP", M_EXP, ErrSOFUnsupported},
		{"Reserved_0x02", 0x02, ErrUnknownMarker},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := NewDecompressor()
			d.SetSource(bytes.NewReader([]byte{0xFF, M_SOI, 0xFF, tc.code, 0x00, 0x02, 0xFF, M_EOI}))
			_, err := d.ReadHeader(false)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestHardeningProgressiveCoefBitsValidation(t *testing.T) {
	buildProg := func(scans [][3]byte) []byte {
		var buf bytes.Buffer
		buf.Write([]byte{0xFF, M_SOI})
		buf.Write([]byte{0xFF, M_DQT, 0x00, 67, 0x00})
		for i := 0; i < 64; i++ {
			buf.WriteByte(1)
		}
		buf.Write([]byte{0xFF, M_SOF2, 0x00, 11, 8, 0, 8, 0, 8, 1, 1, 0x11, 0})
		for _, sc := range scans {
			buf.Write([]byte{0xFF, M_SOS, 0x00, 8, 1, 1, 0x00, sc[0], sc[1], sc[2]})
		}
		buf.Write([]byte{0xFF, M_EOI})
		return buf.Bytes()
	}

	cases := []struct {
		name  string
		scans [][3]byte
	}{
		{"first_scan_refinement", [][3]byte{{0, 0, 0x10}}},
		{"duplicate_initial_dc", [][3]byte{{0, 0, 0x00}, {0, 0, 0x00}}},
		{"skipped_bitplane", [][3]byte{{0, 0, 0x03}, {0, 0, 0x21}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := NewDecompressor()
			d.SetSource(bytes.NewReader(buildProg(tc.scans)))
			_, err := d.ReadHeader(true)
			if err == nil {
				err = d.StartDecompress()
			}
			if !errors.Is(err, ErrBadProgression) {
				t.Fatalf("err = %v, want ErrBadProgression", err)
			}
		})
	}
}

func TestHardeningZeroSamplingStartInputPassNoPanic(t *testing.T) {
	data := []byte{
		0xFF, M_SOI,
		0xFF, M_SOF0, 0x00, 11, 8, 0, 8, 0, 8, 1, 1, 0x00, 0,
		0xFF, M_SOS, 0x00, 8, 1, 1, 0x00, 0, 63, 0,
		0xFF, M_EOI,
	}
	d := NewDecompressor()
	d.SetSource(bytes.NewReader(data))
	if _, err := d.ReadHeader(true); !errors.Is(err, ErrBadSampling) {
		t.Fatalf("ReadHeader err = %v, want ErrBadSampling", err)
	}
	if err := d.StartInputPass(); err == nil {
		t.Fatal("expected error from StartInputPass after failed ReadHeader")
	}
}

func TestHardeningMarkerDataProcessorBudgetAndApp14Preservation(t *testing.T) {
	d := NewDecompressor()
	d.MaxMarkerBytes = 128
	d.SetMarkerDataProcessor(M_COM, func(code int, origLen uint, data []byte) error { return nil })
	d.SetSource(bytes.NewReader([]byte{0xFF, M_SOI, 0xFF, M_COM, 0xFF, 0xFF}))
	if _, err := d.ReadHeader(false); !errors.Is(err, ErrMarkerLimit) {
		t.Fatalf("truncated huge COM err = %v, want ErrMarkerLimit", err)
	}

	var seenAdobe bool
	d2 := NewDecompressor()
	d2.SetMarkerDataProcessor(M_APP14, func(code int, origLen uint, data []byte) error {
		seenAdobe = code == M_APP14 && len(data) == 12
		return nil
	})
	adobe := []byte{
		0xFF, M_SOI,
		0xFF, M_APP14, 0x00, 14, 'A', 'd', 'o', 'b', 'e', 0, 100, 0, 0, 0, 0, 2,
		0xFF, M_EOI,
	}
	d2.SetSource(bytes.NewReader(adobe))
	if _, err := d2.ReadHeader(false); err != nil {
		t.Fatalf("ReadHeader APP14: %v", err)
	}
	if !seenAdobe {
		t.Fatal("APP14 marker processor was not invoked")
	}
	if !d2.SawAdobeMarker || d2.AdobeTransform != 2 {
		t.Fatalf("Adobe metadata lost: saw=%v transform=%d", d2.SawAdobeMarker, d2.AdobeTransform)
	}
}

func TestHardeningSampleRangeLimitInstanceIsolationAndZeroDecompressor(t *testing.T) {
	d1 := NewDecompressor()
	d2 := NewDecompressor()
	prepareRangeLimitTable(d1)
	prepareRangeLimitTable(d2)
	if len(d1.SampleRangeLimit) < 256 || len(d2.SampleRangeLimit) < 256 {
		t.Fatalf("unexpected SampleRangeLimit len %d/%d", len(d1.SampleRangeLimit), len(d2.SampleRangeLimit))
	}
	d1.SampleRangeLimit[10] = 0xFF
	if d2.SampleRangeLimit[10] != 10 {
		t.Fatalf("SampleRangeLimit mutated across instances: got %d, want 10", d2.SampleRangeLimit[10])
	}

	var zero Decompressor
	if _, err := zero.ReadHeader(true); !errors.Is(err, ErrBadState) {
		t.Fatalf("zero.ReadHeader err = %v, want ErrBadState", err)
	}
	if _, err := zero.ConsumeInput(); !errors.Is(err, ErrBadState) {
		t.Fatalf("zero.ConsumeInput err = %v, want ErrBadState", err)
	}
	if err := zero.StartDecompress(); !errors.Is(err, ErrBadState) {
		t.Fatalf("zero.StartDecompress err = %v, want ErrBadState", err)
	}
	if err := zero.FinishDecompress(); !errors.Is(err, ErrBadState) {
		t.Fatalf("zero.FinishDecompress err = %v, want ErrBadState", err)
	}
	var nilD *Decompressor
	nilD.Abort()
	nilD.Reset()
	nilD.SetContext(context.Background())
	CalcOutputDimensions(nilD)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d3 := NewDecompressor()
	d3.SetContext(ctx)
	d3.SetSource(bytes.NewReader([]byte{0xFF, M_SOI, 0xFF, M_EOI}))
	if _, err := d3.ReadHeader(false); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ReadHeader err = %v, want context.Canceled", err)
	}
}

func TestHardeningAdversarialMarkerLimitsAtomicityAndStateMachine(t *testing.T) {
	// [H4] processMarkerData must accumulate d.savedBytes across markers.
	var multiCOM bytes.Buffer
	multiCOM.Write([]byte{0xFF, M_SOI})
	for i := 0; i < 6; i++ {
		multiCOM.Write([]byte{0xFF, M_COM, 0x00, 0xCA}) // 200 bytes payload + 2
		multiCOM.Write(bytes.Repeat([]byte{'a'}, 200))
	}
	multiCOM.Write([]byte{0xFF, M_EOI})
	d := NewDecompressor()
	d.MaxMarkerBytes = 512
	d.SetMarkerDataProcessor(M_COM, func(int, uint, []byte) error { return nil })
	d.SetSource(bytes.NewReader(multiCOM.Bytes()))
	if _, err := d.ReadHeader(false); !errors.Is(err, ErrMarkerLimit) {
		t.Fatalf("cumulative processMarkerData err = %v, want ErrMarkerLimit", err)
	}

	// [M5] getDQT and getDHT must not partially commit table 0 when table 1 fails,
	// and getDHT must not mutate a previously fetched *HuffTable in place.
	d2 := NewDecompressor()
	origQ := &domain.QuantTable{}
	origQ.QuantVal[0] = 77
	d2.QuantTbls[0] = origQ
	var badDQT bytes.Buffer
	badDQT.Write([]byte{0xFF, M_SOI, 0xFF, M_DQT})
	// Table 0 (65 bytes) + Table 1 with bad selector 0x05 (65 bytes) -> length = 132
	badDQT.Write([]byte{0x00, 132, 0x00})
	badDQT.Write(bytes.Repeat([]byte{9}, 64))
	badDQT.WriteByte(0x05) // invalid selector >= 4
	badDQT.Write(bytes.Repeat([]byte{9}, 64))
	badDQT.Write([]byte{0xFF, M_EOI})
	d2.SetSource(bytes.NewReader(badDQT.Bytes()))
	if _, err := d2.ReadHeader(false); !errors.Is(err, ErrBadDQTIndex) {
		t.Fatalf("partial bad DQT err = %v, want ErrBadDQTIndex", err)
	}
	if d2.QuantTbls[0] != origQ || d2.QuantTbls[0].QuantVal[0] != 77 {
		t.Fatal("failed DQT segment partially overwrote QuantTbls[0]")
	}

	origH := &domain.HuffTable{}
	origH.Bits[1] = 1
	origH.HuffVal[0] = 3
	d2.DCHuffTbls[0] = origH
	var badDHT bytes.Buffer
	badDHT.Write([]byte{0xFF, M_SOI, 0xFF, M_DHT})
	// Table 0 (1+16+1=18) + Table 1 bad index 0x09 (18) -> len = 38
	badDHT.Write([]byte{0x00, 38, 0x00, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 5})
	badDHT.Write([]byte{0x09, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 5})
	badDHT.Write([]byte{0xFF, M_EOI})
	d2.Reset()
	d2.SetSource(bytes.NewReader(badDHT.Bytes()))
	if _, err := d2.ReadHeader(false); !errors.Is(err, ErrBadDHTIndex) {
		t.Fatalf("partial bad DHT err = %v, want ErrBadDHTIndex", err)
	}
	if d2.DCHuffTbls[0] != origH || origH.HuffVal[0] != 3 {
		t.Fatal("failed DHT segment partially overwrote or mutated DCHuffTbls[0]")
	}

	// [L2] getDQT rejects Pq > 1 and truncated non-64 DQT lengths.
	for name, seg := range map[string][]byte{
		"prec_2":    append([]byte{0xFF, M_SOI, 0xFF, M_DQT, 0x00, 0x43, 0x20}, append(bytes.Repeat([]byte{1}, 64), 0xFF, M_EOI)...),
		"short_5":   {0xFF, M_SOI, 0xFF, M_DQT, 0x00, 0x08, 0x00, 1, 2, 3, 4, 5, 0xFF, M_EOI},
		"short_16b": {0xFF, M_SOI, 0xFF, M_DQT, 0x00, 0x07, 0x10, 0, 1, 0, 2, 0xFF, M_EOI},
	} {
		dt := NewDecompressor()
		dt.SetSource(bytes.NewReader(seg))
		if _, err := dt.ReadHeader(false); err == nil {
			t.Errorf("%s: expected error, got nil", name)
		}
	}

	// [L2] Non-progressive SOS with Se != 63 must fail with ErrBadProgression.
	badSe := append([]byte{0xFF, M_SOI}, buildMinimalDQTBytes()...)
	badSe = append(badSe,
		0xFF, M_SOF0, 0x00, 11, 8, 0, 8, 0, 8, 1, 1, 0x11, 0,
		0xFF, M_SOS, 0x00, 8, 1, 1, 0x00, 0, 10, 0, // Se=10 != 63
		0xFF, M_EOI,
	)
	dSe := NewDecompressor()
	dSe.SetSource(bytes.NewReader(badSe))
	if _, err := dSe.ReadHeader(true); err != nil {
		t.Fatalf("ReadHeader badSe: %v", err)
	}
	if err := dSe.StartInputPass(); !errors.Is(err, ErrBadProgression) {
		t.Fatalf("non-progressive Se=10 err = %v, want ErrBadProgression", err)
	}

	// [M5] StartDecompress multi-scan failure must not succeed on retry.
	var badProg bytes.Buffer
	badProg.Write([]byte{0xFF, M_SOI})
	badProg.Write(buildMinimalDQTBytes())
	badProg.Write([]byte{0xFF, M_SOF2, 0x00, 11, 8, 0, 8, 0, 8, 1, 1, 0x11, 0})
	// Scan 1 valid DC first (Ss=0, Se=0, Ah=0, Al=0)
	badProg.Write([]byte{0xFF, M_SOS, 0x00, 8, 1, 1, 0x00, 0, 0, 0})
	// Scan 2 invalid duplicate initial DC
	badProg.Write([]byte{0xFF, M_SOS, 0x00, 8, 1, 1, 0x00, 0, 0, 0})
	badProg.Write([]byte{0xFF, M_EOI})
	dp := NewDecompressor()
	dp.SetSource(bytes.NewReader(badProg.Bytes()))
	if _, err := dp.ReadHeader(true); err != nil {
		t.Fatalf("ReadHeader badProg: %v", err)
	}
	if err := dp.StartDecompress(); !errors.Is(err, ErrBadProgression) {
		t.Fatalf("first StartDecompress err = %v, want ErrBadProgression", err)
	}
	if err := dp.StartDecompress(); !errors.Is(err, ErrBadState) {
		t.Fatalf("retry StartDecompress err = %v, want ErrBadState", err)
	}

	// [M5] Reset clears stale frame metadata and StartInputPass rejects pre-ready state.
	dr := NewDecompressor()
	dr.ImageWidth = 320
	dr.ImageHeight = 240
	dr.ProgressiveMode = true
	dr.MCUsPerRow = 20
	dr.MCURowsInScan = 15
	dr.BlocksInMCU = 6
	dr.MCUMembership[0] = 2
	dr.Reset()
	if dr.ImageWidth != 0 || dr.ImageHeight != 0 || dr.ProgressiveMode ||
		dr.MCUsPerRow != 0 || dr.MCURowsInScan != 0 || dr.BlocksInMCU != 0 || dr.MCUMembership[0] != 0 {
		t.Fatalf("Reset retained stale metadata: %dx%d prog=%v mcus=%d/%d blocks=%d",
			dr.ImageWidth, dr.ImageHeight, dr.ProgressiveMode, dr.MCUsPerRow, dr.MCURowsInScan, dr.BlocksInMCU)
	}
	if err := dr.StartInputPass(); !errors.Is(err, ErrBadState) {
		t.Fatalf("StartInputPass before ReadHeader err = %v, want ErrBadState", err)
	}

	// Round-2: SaveMarkers / SetMarkerProcessor clearing curMarker must also clear UnreadMarker.
	dm := NewDecompressor()
	dm.SaveMarkers(M_COM, 100)
	// Truncated COM payload so saveMarker leaves curMarker != nil and UnreadMarker == M_COM.
	dm.SetSource(bytes.NewReader([]byte{0xFF, M_SOI, 0xFF, M_COM, 0x00, 0x20, 0xAA, 0xBB}))
	_, _ = dm.ReadHeader(false)
	if dm.UnreadMarker != M_COM {
		t.Fatalf("expected suspended UnreadMarker == M_COM, got %#x", dm.UnreadMarker)
	}
	dm.SaveMarkers(M_COM, 0)
	if dm.UnreadMarker != 0 {
		t.Fatalf("SaveMarkers left stale UnreadMarker = %#x after discarding curMarker", dm.UnreadMarker)
	}
}

func buildMinimalDQTBytes() []byte {
	out := make([]byte, 0, 69)
	out = append(out, 0xFF, M_DQT, 0x00, 67, 0x00)
	for i := 0; i < 64; i++ {
		out = append(out, 1)
	}
	return out
}
