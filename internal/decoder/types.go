package decoder

import "github.com/dh-kam/djpeg-go/internal/domain"

// SavedMarker is a retained APPn or COM marker payload.
type SavedMarker struct {
	Code           int
	OriginalLength uint
	Data           []byte
}

// Component describes a parsed JPEG component.
type Component struct {
	ID                     int
	Index                  int
	HSampFactor            int
	VSampFactor            int
	QuantizationTableIndex int
	DCHuffmanTableIndex    int
	ACHuffmanTableIndex    int
	WidthInBlocks          int
	HeightInBlocks         int
	DownsampledWidth       int
	DownsampledHeight      int
	DCTHScaledSize         int
	DCTVScaledSize         int
	ComponentNeeded        bool
}

// RawComponent is a decoded downsampled component plane.
type RawComponent struct {
	Component Component
	Width     int
	Height    int
	Stride    int
	Pix       []byte
}

// CoefficientBlock is one 8x8 block of quantized DCT coefficients in natural
// row-major order. Aliasing domain.Block eliminates redundant 128-byte copies
// across progressive scans and IDCT reconstruction.
type CoefficientBlock = domain.Block

// CoefficientComponent is one component's coefficient block array.
type CoefficientComponent struct {
	Component      Component
	WidthInBlocks  int
	HeightInBlocks int
	Blocks         []CoefficientBlock
}
