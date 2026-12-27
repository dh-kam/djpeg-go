package idct

import "github.com/dh-kam/djpeg-go/internal/domain"

// Dispatcher selects the inverse DCT for each block and owns the per-component
// dequantization multiplier tables (jddctmgr.c).
//
// Scaled blocks (anything but 8x8, as used for chroma upsampling and output
// scaling) always use the ISLOW family whatever method was requested; only 8x8
// blocks honor the IFAST and float methods.
type Dispatcher struct {
	method domain.IDCTMethod
	islow  []*ISlowMultTable
	ifast  []*IFASTMultTable
	float  []*FloatMultTable
	limit  *RangeLimitTable
}

// NewDispatcher builds the multiplier tables for the quantization tables of
// the components in decode order.
func NewDispatcher(method domain.IDCTMethod, quant [][domain.DCTSize2]int32) *Dispatcher {
	d := &Dispatcher{method: method, limit: globalRangeLimitTable}
	// ISLOW tables are needed for scaled blocks under every method.
	d.islow = make([]*ISlowMultTable, len(quant))
	for i := range quant {
		d.islow[i] = BuildISlowMultTable(quant[i])
	}
	switch method {
	case domain.IDCTIFast:
		d.ifast = make([]*IFASTMultTable, len(quant))
		for i := range quant {
			d.ifast[i] = BuildIFastMultTable(quant[i])
		}
	case domain.IDCTFloat:
		d.float = make([]*FloatMultTable, len(quant))
		for i := range quant {
			d.float[i] = BuildFloatMultTable(quant[i])
		}
	}
	return d
}

// Block dequantizes and inverse transforms one coefficient block of component
// comp into the rows of out starting at column col. rows and cols are the
// scaled block dimensions (8x8 for unscaled output).
func (d *Dispatcher) Block(comp int, coef []domain.JCOEF, out []domain.BlockRow, col, rows, cols int) {
	if d == nil || comp < 0 || comp >= len(d.islow) || rows <= 0 || cols <= 0 {
		return
	}
	switch {
	case rows == 16 && cols == 16:
		IDCT16x16Impl(coef, d.islow[comp], out, col, d.limit)
	case rows != domain.DCTSize || cols != domain.DCTSize:
		IDCTScaledISlowImpl(coef, d.islow[comp], out, col, rows, cols, d.limit)
	case d.method == domain.IDCTIFast && comp < len(d.ifast):
		IDCTIFastImpl(coef, d.ifast[comp], out, col, d.limit)
	case d.method == domain.IDCTFloat && comp < len(d.float):
		IDCTFloatImpl(coef, d.float[comp], out, col, d.limit)
	default:
		IDCTISlowImpl(coef, d.islow[comp], out, col, d.limit)
	}
}
