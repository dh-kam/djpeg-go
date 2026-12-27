package decoder

import (
	"context"
	"io"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

// The session depends on the four stages below (marker parsing, entropy
// decoding, inverse DCT, and color rendering) only through these interfaces,
// which it defines and the stage_*.go files implement. Adding or swapping a
// parser, entropy coder, IDCT, or rendering strategy requires implementing its
// port and selecting it in the stage factory; the session core does not change.
// The dependency rule test (internal/archtest) keeps all adapter packages
// (including internal/marker) out of every file except the stage_*.go ones.

// Parser status codes (mirroring libjpeg's JPEG_SUSPENDED..JPEG_HEADER_TABLES_ONLY).
const (
	parserSuspended        = 0
	parserReachedSOS       = 1
	parserReachedEOI       = 2
	parserHeaderOK         = 3
	parserHeaderTablesOnly = 4
)

// parserState identifies the lifecycle phase of the frame parser.
type parserState int

const (
	parserStateStart parserState = iota
	parserStateInHeader
	parserStateReady
	parserStatePreload
	parserStatePreScan
	parserStateScanning
	parserStateRawOK
	parserStateBufImage
	parserStateBufPost
	parserStateStopping
)

// frameInfo is a value snapshot of the parsed frame and output parameters.
type frameInfo struct {
	ImageWidth        int
	ImageHeight       int
	OutputWidth       int
	OutputHeight      int
	NumComponents     int
	OutputComponents  int
	DataPrecision     int
	MaxHSampFactor    int
	MaxVSampFactor    int
	MinDCTHScaledSize int
	MinDCTVScaledSize int
	BlockSize         int
	TotalIMCURows     int
	ScaleNum          uint
	ScaleDenom        uint
	JPEGColorSpace    domain.ColorSpace
	OutColorSpace     domain.ColorSpace
	ColorTransform    domain.ColorTransform
	RawDataOut        bool
	OutputGamma       float64
	DoBlockSmoothing  bool
	CCIR601Sampling   bool
	RestartInterval   uint
	Baseline          bool
	Progressive       bool
	Arithmetic        bool
	HasMultipleScans  bool
	InputComplete     bool
	InputScanNumber   int
	OutputScanNumber  int
	RecOutbufHeight   int
	OutputScanline    int
}

// scanComponent describes one component participating in the active scan.
type scanComponent struct {
	Valid           bool
	ComponentIndex  int
	ComponentNeeded bool
	HSampFactor     int
	VSampFactor     int
	DCHScaledSize   int
	DCVScaledSize   int
	MCUWidth        int
	MCUHeight       int
	MCUBlocks       int
	MCUSampleWidth  int
	LastColWidth    int
	LastRowHeight   int
}

// scanLayout caches the geometry of the current scan so per-MCU loops avoid
// querying the parser port repeatedly.
type scanLayout struct {
	CompsInScan   int
	MCUsPerRow    int
	MCURowsInScan int
	BlocksInMCU   int
	Ss, Se        int
	Ah, Al        int
	LimSe         int
	Comps         [domain.MaxCompsInScan]scanComponent
}

// frameParser parses JPEG markers, frame headers, tables and scan transitions.
type frameParser interface {
	ReadHeader(requireImage bool) (int, error)
	ConsumeInput() (int, error)
	StartInputPass() error
	StartDecompress() error
	FinishDecompress() error
	ReadScanlines(scanlines [][]uint8) (int, error)
	SetScanlineReader(fn func(scanlines [][]uint8) (int, error))
	CalcOutputDimensions()
	Reset()
	Abort()

	State() parserState
	SetState(state parserState)

	Source() io.Reader
	SourceLenHint() int
	UnreadMarker() int
	SetUnreadMarker(code int)

	FrameInfo() frameInfo
	ScanLayout() scanLayout
	Components() []Component
	Component(index int) (Component, bool)
	SetComponentNeeded(index int, needed bool)
	PrepareFullImageScanGeometry() error
	ScanQuantTables() ([][domain.DCTSize2]int32, error)

	OutputScanline() int
	SetOutputScanline(row int)
	AdvanceOutputScanline(delta int)

	SetDoFancyUpsampling(enabled bool)
	SetDisableChromaIDCTScaling(disabled bool)
	SetRawDataOut(enabled bool)
	SetScale(numerator, denominator uint)
	SetOutputGamma(gamma float64)
	SetBlockSmoothing(enabled bool)
	SetJPEGColorSpace(cs domain.ColorSpace)
	SetOutColorSpace(cs domain.ColorSpace)
	SetColorTransform(ct domain.ColorTransform)
	SetMaxMarkerBytes(limit int64)
	SetContext(ctx context.Context)

	SaveMarkers(markerCode int, lengthLimit uint) error
	SetMarkerProcessor(markerCode int, processor func(SavedMarker) error) error
	SavedMarkers() []SavedMarker
	SavedBytes() int64

	JFIFInfo() (saw bool, major, minor, densityUnit uint8, xDensity, yDensity uint16)
	AdobeInfo() (saw bool, transform uint8)
	ArithmeticConditioningTable(index int) (dcL, dcU, acK uint8, ok bool)
	ArithmeticConditioningTables() (dcL, dcU, acK [domain.NumArithTbls]uint8)
	QuantizationTable(index int) (values [64]uint16, sent bool, ok bool)
	HuffmanTable(index int, dc bool) (bits [17]uint8, values [256]uint8, sent bool, ok bool)
}

// mcuDecoder decodes the entropy-coded MCUs of one scan.
type mcuDecoder interface {
	// Start positions the decoder at the beginning of the scan's
	// entropy-coded segment.
	Start(segment []byte)
	// DecodeMCU decodes the next MCU into blocks, which the caller has zeroed.
	// Coefficients are quantized and in natural order.
	DecodeMCU(blocks []domain.Block) error
}

// fastSequentialMCUDecoder is optionally implemented by mcuDecoder adapters
// that can decode a sequential MCU with sparse block clearing and report a
// bitmask of DC-only blocks so IDCT can take its fast DC-only fill path.
type fastSequentialMCUDecoder interface {
	CanFastSequential() bool
	DecodeMCUFast(blocks []domain.Block, dirtyMask *uint16) (uint16, error)
}

// releasableMCUDecoder is optionally implemented by mcuDecoder adapters that
// hold pooled derived tables to return when the scan finishes.
type releasableMCUDecoder interface {
	Release()
}

// blockTransformer dequantizes and inverse transforms coefficient blocks.
type blockTransformer interface {
	// Block transforms the block of component comp into the rows of out
	// starting at column col; rows and cols are the scaled block size.
	Block(comp int, coef []domain.JCOEF, out []domain.BlockRow, col, rows, cols int)
}

// flatBlockTransformer is optionally implemented by blockTransformer adapters
// that can transform directly into a contiguous plane slice with constant row
// stride and a DC-only shortcut.
type flatBlockTransformer interface {
	BlockFlat(comp int, coef []domain.JCOEF, dst []byte, stride, rows, cols int, dcOnly bool)
}

// rowRenderer upsamples and color converts component planes into output rows.
type rowRenderer interface {
	// Row renders output row rowGroup from planes ([component][row][column]).
	Row(planes [][][]byte, rowGroup int, out []byte)
}

// windowedRowRenderer is optionally implemented by rowRenderer adapters that
// support circular ring-buffered planes for iMCU-row streaming.
type windowedRowRenderer interface {
	RowWindow(planes [][][]byte, planeHeights []int, rowGroup int, out []byte)
}

// scratchEstimator is optionally implemented by rowRenderer adapters that
// allocate internal row scratch buffers so setupColorPipeline can charge them
// against the memory budget up front.
type scratchEstimator interface {
	ScratchBytes() int64
}

// rendererOptions are the session parameters the renderer depends on.
type rendererOptions struct {
	fancyUpsampling          bool
	disableChromaIDCTScaling bool
}

// stageFactory creates the stages for the frame the parser has just described.
type stageFactory interface {
	// NewParser creates the frame parser bound to r.
	NewParser(r io.Reader) frameParser
	// NewMCUDecoder creates the entropy decoder for the current scan.
	NewMCUDecoder(p frameParser) (mcuDecoder, error)
	// NewTransformer creates the inverse transform for the given per-component
	// quantization tables.
	NewTransformer(method domain.IDCTMethod, quant [][domain.DCTSize2]int32) blockTransformer
	// NewRenderer creates the row renderer for the frame's color conversion.
	NewRenderer(p frameParser, opts rendererOptions) rowRenderer
}
