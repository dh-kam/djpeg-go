package idct

import "github.com/dh-kam/djpeg-go/internal/domain"

// Dispatcher selects the inverse DCT for each block and owns the per-component
// dequantization multiplier tables (jddctmgr.c).
//
// Scaled blocks (anything but 8x8, as used for chroma upsampling and output
// scaling) always use the ISLOW family whatever method was requested; only 8x8
// blocks honor the IFAST and float methods.
//
// A Dispatcher is owned by a single decoding goroutine and reuses ws across
// blocks to avoid per-block stack zeroing.
type Dispatcher struct {
	method   domain.IDCTMethod
	islowBuf [domain.MaxCompsInScan]ISlowMultTable
	islow    []ISlowMultTable
	ifast    []IFASTMultTable
	float    []FloatMultTable
	ws       [8 * 16]int64
	limit    *RangeLimitTable
}

// NewDispatcher builds the multiplier tables for the quantization tables of
// the components in decode order.
func NewDispatcher(method domain.IDCTMethod, quant [][domain.DCTSize2]int32) *Dispatcher {
	d := &Dispatcher{method: method, limit: globalRangeLimitTable}
	n := len(quant)
	// ISLOW tables are needed for scaled blocks under every method.
	if n <= len(d.islowBuf) {
		d.islow = d.islowBuf[:n]
	} else {
		d.islow = make([]ISlowMultTable, n)
	}
	for i := range quant {
		fillISlowMultTable(&d.islow[i], quant[i])
	}
	switch method {
	case domain.IDCTIFast:
		d.ifast = make([]IFASTMultTable, n)
		for i := range quant {
			fillIFastMultTable(&d.ifast[i], quant[i])
		}
	case domain.IDCTFloat:
		d.float = make([]FloatMultTable, n)
		for i := range quant {
			fillFloatMultTable(&d.float[i], quant[i])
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
		idct16x16Rows(coef, &d.islow[comp], out, col, &d.ws)
	case rows != domain.DCTSize || cols != domain.DCTSize:
		IDCTScaledISlowImpl(coef, &d.islow[comp], out, col, rows, cols, d.limit)
	case d.method == domain.IDCTIFast && comp < len(d.ifast):
		idctIFastRows(coef, &d.ifast[comp], out, col, &d.ws)
	case d.method == domain.IDCTFloat && comp < len(d.float):
		IDCTFloatImpl(coef, &d.float[comp], out, col, d.limit)
	default:
		idctISlowRows(coef, &d.islow[comp], out, col, &d.ws)
	}
}

// BlockFlat dequantizes and inverse transforms one coefficient block directly
// into a contiguous plane slice dst with constant row stride, avoiding
// per-row slice-header indirection and per-block workspace zeroing.
func (d *Dispatcher) BlockFlat(comp int, coef []domain.JCOEF, dst []byte, stride, rows, cols int, dcOnly bool) {
	if d == nil || comp < 0 || comp >= len(d.islow) || rows <= 0 || cols <= 0 || stride < cols {
		return
	}
	switch {
	case rows == domain.DCTSize && cols == domain.DCTSize:
		switch d.method {
		case domain.IDCTIFast:
			if comp < len(d.ifast) {
				idctIFastFlat(coef, &d.ifast[comp], dst, stride, &d.ws, dcOnly)
				return
			}
		case domain.IDCTFloat:
			if comp < len(d.float) {
				var rowBuf [domain.DCTSize]domain.BlockRow
				if len(dst) < (domain.DCTSize-1)*stride+domain.DCTSize {
					return
				}
				for r := 0; r < domain.DCTSize; r++ {
					rowBuf[r] = dst[r*stride : r*stride+domain.DCTSize]
				}
				IDCTFloatImpl(coef, &d.float[comp], rowBuf[:], 0, d.limit)
				return
			}
		}
		idctISlowFlat(coef, &d.islow[comp], dst, stride, &d.ws, dcOnly)
	case rows == 16 && cols == 16:
		idct16x16Flat(coef, &d.islow[comp], dst, stride, &d.ws, dcOnly)
	default:
		if rows > 16 || len(dst) < (rows-1)*stride+cols {
			return
		}
		var rowBuf [16]domain.BlockRow
		for r := 0; r < rows; r++ {
			rowBuf[r] = dst[r*stride : r*stride+cols]
		}
		IDCTScaledISlowImpl(coef, &d.islow[comp], rowBuf[:rows], 0, rows, cols, d.limit)
	}
}
