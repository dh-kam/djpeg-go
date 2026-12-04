// Package decoder is the decoding use-case layer. It drives one decompression
// session: it asks the marker package to parse the stream, selects the entropy
// decoder, inverse DCT and color rendering stages for the parsed frame, and
// serves scanlines, raw component rows or DCT coefficients to the facades.
//
// The file layout follows the stages of a session:
//
//	options.go       session parameters set before decoding starts
//	startup.go       header consumption and stage selection
//	scandata.go      extraction of the entropy-coded segment, restart markers
//	mcu.go           entropy decoding of one MCU row (sequential Huffman, arithmetic)
//	coefficients.go  whole-image coefficient decoding (progressive scans, coefficient output)
//	reconstruct.go   dequantization and inverse DCT into component planes
//	scanlines.go     output scanlines (rendering via internal/render), skipping, teardown
//	rawdata.go       raw (downsampled) component output
//	accessors.go     read-only views of the parsed state
//	types.go         result types handed to the facades
package decoder

import (
	"errors"
	"fmt"
	"io"

	"github.com/dh-kam/djpeg-go/internal/domain"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

// Decoder holds all state for JPEG decoding.
type Decoder struct {
	d *marker.Decompressor

	scanData []byte

	mcu    mcuDecoder // entropy decoder of the current scan
	stages stageFactory

	idctMethod domain.IDCTMethod

	idct blockTransformer

	outputBuf [16]domain.BlockRow
	blocks    []domain.Block

	quantTables [][domain.DCTSize2]int32

	renderer rowRenderer

	componentBuf [][][]byte

	rowGroupCtr    int
	rowGroupsAvail int
	currentIMCURow int
	totalIMCURows  int
	allDecoded     bool

	DoFancyUpsampling        bool
	DisableChromaIDCTScaling bool

	// Caller overrides of the color handling inferred from the stream.
	inputColorSpace  override[domain.ColorSpace]
	outputColorSpace override[domain.ColorSpace]
	colorTransform   override[domain.ColorTransform]

	mem memoryBudget
}

var (
	ErrUnsupportedJPEG     = errors.New("jpeg: unsupported JPEG format")
	ErrDecodeFailed        = errors.New("jpeg: decode failed")
	ErrMemoryLimitExceeded = errors.New("jpeg: memory limit exceeded")
)

func New(r io.Reader) *Decoder {
	d := marker.NewDecompressor()
	d.SetSource(r)
	d.DoFancyUpsampling = true
	dec := &Decoder{d: d, idctMethod: domain.IDCTISlow, DoFancyUpsampling: true, stages: defaultStages{}}
	d.SetScanlineReader(dec.readScanlines)
	return dec
}

// Abort resets decompression state without destroying the decoder.
func (dec *Decoder) Abort() {
	dec.d.Abort()
	dec.scanData = nil
	dec.mcu = nil
	dec.idct = nil
	dec.outputBuf = [16]domain.BlockRow{}
	dec.blocks = nil
	dec.quantTables = nil
	dec.renderer = nil
	dec.componentBuf = nil
	dec.rowGroupCtr = 0
	dec.rowGroupsAvail = 0
	dec.currentIMCURow = 0
	dec.totalIMCURows = 0
	dec.allDecoded = false
	dec.mem.reset()
}

func checkedBufferLen(rows, rowWidth int) (int, error) {
	if rows < 0 || rowWidth < 0 {
		return 0, fmt.Errorf("%w: negative buffer dimension rows=%d rowWidth=%d", ErrDecodeFailed, rows, rowWidth)
	}
	if rows == 0 || rowWidth == 0 {
		return 0, nil
	}
	maxInt := int(^uint(0) >> 1)
	if rows > maxInt/rowWidth {
		return 0, fmt.Errorf("%w: component buffer too large rows=%d rowWidth=%d", ErrMemoryLimitExceeded, rows, rowWidth)
	}
	return rows * rowWidth, nil
}

func (dec *Decoder) reserveMemory(bytes int64, purpose string) error {
	return dec.mem.reserve(bytes, purpose)
}

func DecodeToRGB(r io.Reader) (pixels []byte, width, height, components int, err error) {
	dec := New(r)
	w, h, _, _, err := dec.ReadHeader()
	if err != nil {
		return nil, 0, 0, 0, err
	}
	width, height = w, h
	if err := dec.StartDecompress(); err != nil {
		return nil, 0, 0, 0, err
	}
	components = dec.OutputComponents()
	rowStride := width * components
	pixels = make([]byte, height*rowStride)
	scanline := make([]byte, rowStride)
	for y := 0; y < height; y++ {
		n, err := dec.ReadScanlines([][]byte{scanline})
		if err != nil {
			return nil, 0, 0, 0, err
		}
		if n == 0 {
			break
		}
		copy(pixels[y*rowStride:], scanline)
	}
	dec.FinishDecompress()
	return pixels, width, height, components, nil
}
