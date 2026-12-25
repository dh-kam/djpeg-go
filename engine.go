package djpeg

import (
	"context"
	"io"

	internaldecoder "github.com/dh-kam/djpeg-go/internal/decoder"
	"github.com/dh-kam/djpeg-go/internal/domain"
)

// The public Decoder talks to the decoding session through these role
// interfaces instead of the concrete session type. Each role is small and
// cohesive, so code (and tests) that need one concern depend on that concern
// only, and a different session implementation can be substituted.

// headerEngine parses the stream header and optional markers.
type headerEngine interface {
	ReadHeader() (int, int, int, domain.ColorSpace, error)
	ReadHeaderStatus(requireImage bool) (int, error)
	ConsumeInput() (int, error)
	CalcOutputDimensions()
	SaveMarkers(markerCode int, lengthLimit uint) error
	SetMarkerProcessor(markerCode int, processor func(internaldecoder.SavedMarker) error) error
	SavedMarkers() []internaldecoder.SavedMarker
}

// sessionEngine controls the lifetime of a decompression session.
type sessionEngine interface {
	StartDecompress() error
	FinishDecompress() error
	Abort()
	ReleaseDecodeBuffers()
	MemoryUsed() int64
}

// scanlineEngine serves output scanlines.
type scanlineEngine interface {
	ReadScanlines(scanlines [][]uint8) (int, error)
	SkipScanlines(numLines int) (int, error)
	OutputScanline() int
	RecommendedOutputBufferHeight() int
}

// rawEngine serves raw (downsampled) component rows.
type rawEngine interface {
	ReadRawData() ([]internaldecoder.RawComponent, error)
	ReadRawDataRows(maxLines int) ([]internaldecoder.RawComponent, int, error)
	RawDataLinesPerIMCURow() int
}

// coefficientEngine serves quantized DCT coefficients.
type coefficientEngine interface {
	ReadCoefficients() ([]internaldecoder.CoefficientComponent, error)
}

// optionEngine sets session parameters before decoding starts.
type optionEngine interface {
	SetBlockSmoothing(enabled bool)
	SetChromaIDCTScaling(enabled bool)
	SetColorTransform(transform domain.ColorTransform) error
	SetContext(ctx context.Context)
	SetFancyUpsampling(fancy bool)
	SetIDCTMethod(method domain.IDCTMethod)
	SetInputColorSpace(space domain.ColorSpace) error
	SetMaxMemory(bytes int64) error
	SetOutputColorSpace(space domain.ColorSpace) error
	SetOutputGamma(gamma float64)
	SetRawDataOut(enabled bool)
	SetScale(numerator, denominator uint)
}

// frameEngine describes the parsed frame and output geometry.
type frameEngine interface {
	ImageWidth() int
	ImageHeight() int
	NumComponents() int
	DataPrecision() int
	MaxHSampFactor() int
	MaxVSampFactor() int
	MinDCTHScaledSize() int
	MinDCTVScaledSize() int
	BlockSize() int
	ScaleNum() uint
	ScaleDenom() uint
	OutputWidth() int
	OutputHeight() int
	OutputComponents() int
	OutColorSpace() domain.ColorSpace
	JPEGColorSpace() domain.ColorSpace
	RawDataOut() bool
	OutputGamma() float64
	DoBlockSmoothing() bool
	Components() []internaldecoder.Component
}

// streamInfoEngine describes the stream: coding process, scans, tables, JFIF/Adobe.
type streamInfoEngine interface {
	IsBaseline() bool
	IsProgressive() bool
	IsArithmetic() bool
	InputComplete() bool
	HasMultipleScans() bool
	InputScanNumber() int
	OutputScanNumber() int
	JFIFInfo() (saw bool, major, minor, densityUnit uint8, xDensity, yDensity uint16)
	AdobeInfo() (saw bool, transform uint8)
	RestartInterval() uint
	CCIR601Sampling() bool
	ScanParameters() internaldecoder.ScanParameters
	ArithmeticConditioningTable(index int) (dcL, dcU, acK uint8, ok bool)
	ArithmeticConditioningTables() (dcL, dcU, acK [domain.NumArithTbls]uint8)
	QuantizationTable(index int) (values [64]uint16, sent bool, ok bool)
	HuffmanTable(index int, dc bool) (bits [17]uint8, values [256]uint8, sent bool, ok bool)
}

// engine is the complete session contract the public Decoder relies on.
type engine interface {
	headerEngine
	sessionEngine
	scanlineEngine
	rawEngine
	coefficientEngine
	optionEngine
	frameEngine
	streamInfoEngine
}

var _ engine = (*internaldecoder.Decoder)(nil)

// newEngine creates the session for a stream. It is a variable so tests can
// substitute a different implementation.
var newEngine = func(r io.Reader) engine { return internaldecoder.New(r) }
