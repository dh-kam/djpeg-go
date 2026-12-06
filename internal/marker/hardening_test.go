package marker

import (
	"bytes"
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
