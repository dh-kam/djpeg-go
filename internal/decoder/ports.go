package decoder

import (
	"github.com/dh-kam/djpeg-go/internal/domain"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

// The session depends on the three stages below only through these small
// interfaces, which it defines and the stage_*.go files implement. Adding an
// entropy coder, an IDCT or a rendering strategy means adding an
// implementation and selecting it in the stage factory; the session code does
// not change. The dependency rule test (internal/archtest) keeps the adapter
// packages out of every file except the stage_*.go ones.

// mcuDecoder decodes the entropy-coded MCUs of one scan.
type mcuDecoder interface {
	// Start positions the decoder at the beginning of the scan's
	// entropy-coded segment.
	Start(segment []byte)
	// DecodeMCU decodes the next MCU into blocks, which the caller has zeroed.
	// Coefficients are quantized and in natural order.
	DecodeMCU(blocks []domain.Block) error
}

// blockTransformer dequantizes and inverse transforms coefficient blocks.
type blockTransformer interface {
	// Block transforms the block of component comp into the rows of out
	// starting at column col; rows and cols are the scaled block size.
	Block(comp int, coef []domain.JCOEF, out []domain.BlockRow, col, rows, cols int)
}

// rowRenderer upsamples and color converts component planes into output rows.
type rowRenderer interface {
	// Row renders output row rowGroup from planes ([component][row][column]).
	Row(planes [][][]byte, rowGroup int, out []byte)
}

// rendererOptions are the session parameters the renderer depends on.
type rendererOptions struct {
	fancyUpsampling          bool
	disableChromaIDCTScaling bool
}

// stageFactory creates the stages for the frame the parser has just described.
type stageFactory interface {
	// NewMCUDecoder creates the entropy decoder for the current scan.
	NewMCUDecoder(d *marker.Decompressor) (mcuDecoder, error)
	// NewTransformer creates the inverse transform for the given per-component
	// quantization tables.
	NewTransformer(method domain.IDCTMethod, quant [][domain.DCTSize2]int32) blockTransformer
	// NewRenderer creates the row renderer for the frame's color conversion.
	NewRenderer(d *marker.Decompressor, opts rendererOptions) rowRenderer
}
