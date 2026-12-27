// Package decoder is the decoding use-case layer. It drives one decompression
// session: it asks the frame parser port to parse the stream, selects the
// entropy decoder, inverse DCT and color rendering stages for the parsed frame,
// and serves scanlines, raw component rows or DCT coefficients to the facades.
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
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

// Decoder holds all state for a single JPEG decompression session.
//
// A Decoder instance is owned by a single goroutine and is not safe for
// concurrent use (including asynchronous Abort or SetContext calls while
// another goroutine is decoding).
type Decoder struct {
	p   frameParser
	ctx context.Context

	scan             scanLayout
	scanData         []byte
	scanDataPoolPtr  *[]byte
	scanDataReserved int64
	rawRowReserved   int64
	memSavedCharged  int64

	mcu     mcuDecoder // entropy decoder of the current scan
	fastMCU fastSequentialMCUDecoder
	stages  stageFactory

	idctMethod domain.IDCTMethod

	idct     blockTransformer
	flatIDCT flatBlockTransformer

	outputBuf [16]domain.BlockRow
	blocksBuf [domain.MaxBlocksInMCU]domain.Block
	blocks    []domain.Block
	mcuDirty  uint16

	quantTables [][domain.DCTSize2]int32

	renderer       rowRenderer
	windowRenderer windowedRowRenderer

	componentBufArr [domain.MaxCompsInScan][][]byte
	compFlatArr     [domain.MaxCompsInScan][]byte
	compStrideArr   [domain.MaxCompsInScan]int
	planeHeightsArr [domain.MaxCompsInScan]int

	componentBuf      [][][]byte
	compFlat          [][]byte
	compStride        []int
	planeHeights      []int
	streamFlatPoolPtr *[]byte
	streamRowsPoolPtr *[][]byte

	streaming          bool
	streamLookahead    int
	streamRowsPerIMCU  int
	streamCurIMCU      int
	streamNextBoundary int
	outputHeight       int

	rowGroupCtr    int
	rowGroupsAvail int
	currentIMCURow int
	totalIMCURows  int
	allDecoded     bool

	DoFancyUpsampling        bool
	DisableChromaIDCTScaling bool

	// Header-inferred defaults saved right after ReadHeader so resetting an
	// override to auto restores the stream's original color metadata.
	headerParsed          bool
	defaultJPEGColorSpace domain.ColorSpace
	defaultOutColorSpace  domain.ColorSpace
	defaultColorTransform domain.ColorTransform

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
	return newWithStages(r, defaultStages{})
}

func newWithStages(r io.Reader, stages stageFactory) *Decoder {
	p := stages.NewParser(r)
	dec := &Decoder{
		p:                 p,
		idctMethod:        domain.IDCTISlow,
		DoFancyUpsampling: true,
		stages:            stages,
	}
	p.SetScanlineReader(dec.readScanlines)
	return dec
}

// Abort resets decompression state without destroying the decoder.
func (dec *Decoder) Abort() {
	dec.p.Abort()
	dec.releaseDecodeBuffers()
	dec.headerParsed = false
	dec.defaultJPEGColorSpace = domain.CSUnknown
	dec.defaultOutColorSpace = domain.CSUnknown
	dec.defaultColorTransform = domain.CTNone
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

func (dec *Decoder) resetBudgetForDecode() error {
	dec.mem.reset()
	dec.memSavedCharged = 0
	return dec.syncSavedMarkerBudget()
}

func (dec *Decoder) syncSavedMarkerBudget() error {
	saved := dec.p.SavedBytes()
	if delta := saved - dec.memSavedCharged; delta > 0 {
		if err := dec.mem.reserve(delta, "saved markers"); err != nil {
			return err
		}
		dec.memSavedCharged = saved
	} else if delta < 0 {
		dec.mem.release(-delta)
		dec.memSavedCharged = saved
	}
	return nil
}

func (dec *Decoder) tightenMarkerBudget() {
	if dec.mem.limit <= 0 {
		return
	}
	avail := dec.mem.limit - dec.mem.used
	if avail < 0 {
		avail = 0
	}
	capBytes := dec.p.SavedBytes() + avail
	if capBytes <= 0 {
		dec.p.SetMaxMarkerBytes(-1)
	} else {
		dec.p.SetMaxMarkerBytes(capBytes)
	}
}

func (dec *Decoder) restoreMarkerBudget() {
	dec.p.SetMaxMarkerBytes(dec.mem.limit)
}

func (dec *Decoder) failDecompress() {
	dec.p.Reset()
	dec.releaseDecodeBuffers()
	dec.clearHeaderDefaults()
}

func (dec *Decoder) isActiveOutput() bool {
	switch dec.p.State() {
	case parserStatePreScan, parserStateScanning, parserStateRawOK, parserStateStopping:
		return true
	default:
		return false
	}
}

func (dec *Decoder) checkContext() error {
	if dec.ctx == nil {
		return nil
	}
	return dec.ctx.Err()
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
	rowStride, err := checkedBufferLen(width, components)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	totalBytes, err := checkedBufferLen(height, rowStride)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	pixels = make([]byte, totalBytes)
	scanline := make([]byte, rowStride)
	scanlineRows := [][]byte{scanline}
	for y := 0; y < height; y++ {
		n, err := dec.ReadScanlines(scanlineRows)
		if err != nil {
			return nil, 0, 0, 0, err
		}
		if n == 0 {
			break
		}
		copy(pixels[y*rowStride:], scanline)
	}
	if err := dec.FinishDecompress(); err != nil {
		return nil, 0, 0, 0, err
	}
	return pixels, width, height, components, nil
}
