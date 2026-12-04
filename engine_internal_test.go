package djpeg

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	internaldecoder "github.com/dh-kam/djpeg-go/internal/decoder"
	"github.com/dh-kam/djpeg-go/internal/domain"
)

// failingHeader decorates a real session and makes header parsing fail. It
// shows the public Decoder depends only on the engine contract.
type failingHeader struct {
	engine
	err error
}

func (f failingHeader) ReadHeader() (int, int, int, domain.ColorSpace, error) {
	return 0, 0, 0, domain.CSUnknown, f.err
}

func TestPublicDecoderMapsSessionErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		is   error
	}{
		{"unsupported", internaldecoder.ErrUnsupportedJPEG, ErrUnsupported},
		{"memory", internaldecoder.ErrMemoryLimitExceeded, ErrMemoryLimit},
		{"other", errors.New("jpeg: boom"), nil},
	}
	for _, c := range cases {
		d := NewDecoder(strings.NewReader("ignored"))
		d.dec = failingHeader{engine: d.dec, err: c.err}
		_, err := d.ReadHeader()
		switch {
		case c.is != nil && !errors.Is(err, c.is):
			t.Errorf("%s: error %v does not match %v", c.name, err, c.is)
		case c.is == nil && !errors.Is(err, c.err):
			t.Errorf("%s: %v does not wrap the session error", c.name, err)
		}
	}
}

// countingEngine records which role of the contract the facade exercised.
type countingEngine struct {
	engine
	scanlineReads int
}

func (c *countingEngine) ReadScanlines(rows [][]uint8) (int, error) {
	c.scanlineReads++
	return c.engine.ReadScanlines(rows)
}

func TestPublicDecoderReadsScanlinesThroughEngine(t *testing.T) {
	data, err := os.ReadFile("tests/testdata/gray_8x8.jpg")
	if err != nil {
		t.Fatal(err)
	}
	d := NewDecoder(bytes.NewReader(data))
	ce := &countingEngine{engine: d.dec}
	d.dec = ce
	if _, err := d.ReadHeader(); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	row := make([]byte, d.OutputConfig().Stride)
	if n, err := d.ReadScanlines([][]byte{row}); err != nil || n != 1 {
		t.Fatalf("ReadScanlines = %d, %v", n, err)
	}
	if ce.scanlineReads != 1 {
		t.Fatalf("engine saw %d scanline reads, want 1", ce.scanlineReads)
	}
}
