package decoder

import (
	"bytes"
	"io"
	"os"
	"testing"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

// These tests exercise the stage ports: the session must work with any
// implementation of them, not only the production adapters.

func decodeGray(t *testing.T, stages stageFactory) []byte {
	t.Helper()
	data, err := os.ReadFile("../../tests/testdata/gray_8x8.jpg")
	if err != nil {
		t.Fatal(err)
	}
	dec := New(bytes.NewReader(data))
	dec.stages = stages
	w, h, _, _, err := dec.ReadHeader()
	if err != nil {
		t.Fatal(err)
	}
	if err := dec.StartDecompress(); err != nil {
		t.Fatal(err)
	}
	pix := make([]byte, 0, w*h)
	for y := 0; y < h; y++ {
		row := make([]byte, w)
		if n, err := dec.ReadScanlines([][]byte{row}); err != nil || n != 1 {
			t.Fatalf("ReadScanlines: %d, %v", n, err)
		}
		pix = append(pix, row...)
	}
	return pix
}

// invertingStages wraps the production stages and negates every sample the
// inverse transform produces.
type invertingStages struct{ defaultStages }

type invertingTransformer struct{ blockTransformer }

func (invertingStages) NewTransformer(m domain.IDCTMethod, q [][domain.DCTSize2]int32) blockTransformer {
	return invertingTransformer{defaultStages{}.NewTransformer(m, q)}
}

func (t invertingTransformer) Block(comp int, coef []domain.JCOEF, out []domain.BlockRow, col, rows, cols int) {
	t.blockTransformer.Block(comp, coef, out, col, rows, cols)
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			out[r][col+c] = 255 - out[r][col+c]
		}
	}
}

func TestSessionUsesTheTransformPort(t *testing.T) {
	base := decodeGray(t, defaultStages{})
	inv := decodeGray(t, invertingStages{})
	if len(base) == 0 || len(base) != len(inv) {
		t.Fatalf("sizes %d / %d", len(base), len(inv))
	}
	for i := range base {
		if inv[i] != 255-base[i] {
			t.Fatalf("sample %d = %d, want %d", i, inv[i], 255-base[i])
		}
	}
}

// failingEntropy replaces the entropy stage to prove errors from a port
// surface through the session.
type failingEntropyStages struct{ defaultStages }

func (failingEntropyStages) NewMCUDecoder(frameParser) (mcuDecoder, error) {
	return nil, errFakeEntropy
}

var errFakeEntropy = bytes.ErrTooLarge

func TestSessionSurfacesEntropyStageErrors(t *testing.T) {
	data, err := os.ReadFile("../../tests/testdata/gray_8x8.jpg")
	if err != nil {
		t.Fatal(err)
	}
	dec := New(bytes.NewReader(data))
	dec.stages = failingEntropyStages{}
	if _, _, _, _, err := dec.ReadHeader(); err != nil {
		t.Fatal(err)
	}
	if err := dec.StartDecompress(); err != errFakeEntropy {
		t.Fatalf("StartDecompress error = %v, want %v", err, errFakeEntropy)
	}
}

// constantRenderer ignores the planes entirely.
type constantRenderer struct{ v byte }

func (c constantRenderer) Row(_ [][][]byte, _ int, out []byte) {
	for i := range out {
		out[i] = c.v
	}
}

type constantRenderStages struct{ defaultStages }

func (constantRenderStages) NewRenderer(frameParser, rendererOptions) rowRenderer {
	return constantRenderer{v: 77}
}

func TestSessionUsesTheRenderPort(t *testing.T) {
	for i, v := range decodeGray(t, constantRenderStages{}) {
		if v != 77 {
			t.Fatalf("sample %d = %d, want the renderer's 77", i, v)
		}
	}
}

// recordingParser wraps a real parser to verify the session interacts through
// the frameParser port rather than a concrete marker.Decompressor.
type recordingParser struct {
	frameParser
	readHeaderCalls int
}

func (rp *recordingParser) ReadHeader(requireImage bool) (int, error) {
	rp.readHeaderCalls++
	return rp.frameParser.ReadHeader(requireImage)
}

type recordingParserStages struct {
	defaultStages
	last *recordingParser
}

func (s *recordingParserStages) NewParser(r io.Reader) frameParser {
	rp := &recordingParser{frameParser: s.defaultStages.NewParser(r)}
	s.last = rp
	return rp
}

func (s *recordingParserStages) NewMCUDecoder(p frameParser) (mcuDecoder, error) {
	if rp, ok := p.(*recordingParser); ok {
		return s.defaultStages.NewMCUDecoder(rp.frameParser)
	}
	return s.defaultStages.NewMCUDecoder(p)
}

func TestSessionUsesTheParserPort(t *testing.T) {
	data, err := os.ReadFile("../../tests/testdata/gray_8x8.jpg")
	if err != nil {
		t.Fatal(err)
	}
	stages := &recordingParserStages{}
	dec := newWithStages(bytes.NewReader(data), stages)
	if _, _, _, _, err := dec.ReadHeader(); err != nil {
		t.Fatalf("ReadHeader: %v", err)
	}
	if stages.last == nil || stages.last.readHeaderCalls != 1 {
		t.Fatalf("expected ReadHeader through parser port once, got %v", stages.last)
	}
	if err := dec.StartDecompress(); err != nil {
		t.Fatalf("StartDecompress: %v", err)
	}
	row := make([]byte, dec.OutputWidth()*dec.OutputComponents())
	if n, err := dec.ReadScanlines([][]byte{row}); err != nil || n != 1 {
		t.Fatalf("ReadScanlines = %d, %v", n, err)
	}
}
