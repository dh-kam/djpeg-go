// Package colorconv provides the color conversion lookup tables of the
// decompression pipeline (jdcolor.c): the fixed-point YCbCr and big-gamut
// YCbCr to RGB tables and the RGB to luma tables.
//
// It depends only on the domain package.
package colorconv

import "github.com/dh-kam/djpeg-go/internal/domain"

const (
	scaleBits = 16
	oneHalf   = 1 << (scaleBits - 1)
)

// fix scales a real number to SCALEBITS fixed point (the FIX() macro).
func fix(x float64) int32 {
	return int32(x*(1<<scaleBits) + 0.5)
}

// Tables are the precomputed lookup tables for one JPEG-to-output conversion.
// A table set that a conversion does not need is nil.
//
// YCbCr to RGB, indexed by the 8-bit Cb or Cr sample:
//
//	R = Y + CrR[Cr]
//	G = Y + (CbG[Cb] + CrG[Cr]) >> 16
//	B = Y + CbB[Cb]
//
// CrR and CbB are already descaled; CrG and CbG are still scaled by 2^16
// (CbG includes the rounding term).
type Tables struct {
	CrR, CbB, CrG, CbG []int

	// Compact fixed-size copies for zero-BCE L1-friendly inner loops.
	CrRArr [256]int16
	CbBArr [256]int16
	CrGArr [256]int32
	CbGArr [256]int32
	HasYCC bool

	// RGB to luma: Y = (RY[R] + GY[G] + BY[B]) >> 16 (BY includes rounding).
	RY, GY, BY []int32

	consts Constants
}

// Constants selects the YCbCr coefficients the tables are built from.
type Constants int

const (
	// ConstantsIJG are the libjpeg 9 coefficients (1.402, 1.772, 0.714136286,
	// 0.344136286).
	ConstantsIJG Constants = iota
	// ConstantsTurbo are the libjpeg-turbo coefficients (1.40200, 1.77200,
	// 0.71414, 0.34414), used to match output of libjpeg-turbo based decoders
	// such as ImageMagick and Poppler.
	ConstantsTurbo
)

// NewTables builds the lookup tables needed to convert samples of color space
// jpeg to color space out with the libjpeg 9 coefficients. Unknown color
// spaces behave like YCbCr (input) and RGB (output).
func NewTables(jpeg, out domain.ColorSpace) *Tables {
	return NewTablesFor(jpeg, out, ConstantsIJG)
}

var (
	sharedEmptyTables = &Tables{}
	sharedYCCIJG      = buildTables(ConstantsIJG, false, false)
	sharedYCCTurbo    = buildTables(ConstantsTurbo, false, false)
	sharedBGYCC       = buildTables(ConstantsIJG, true, false)
	sharedRGBY        = buildTables(ConstantsIJG, false, true)
)

func buildTables(c Constants, bigGamut, rgbY bool) *Tables {
	t := &Tables{consts: c}
	switch {
	case rgbY:
		t.buildRGBYTables()
	case bigGamut:
		t.buildBigGamutYCCTables()
	default:
		t.buildYCCTables()
	}
	return t
}

// NewTablesFor is NewTables with an explicit choice of YCbCr coefficients.
// The returned Tables are immutable and shared across decoders.
func NewTablesFor(jpeg, out domain.ColorSpace, c Constants) *Tables {
	jpeg, out = domain.NormalizeConversion(jpeg, out)
	switch out {
	case domain.CSGrayScale:
		switch jpeg {
		case domain.CSRGB, domain.CSBGRGB:
			return sharedRGBY
		case domain.CSYCCK:
			if c == ConstantsTurbo {
				return sharedYCCTurbo
			}
			return sharedYCCIJG
		}
	case domain.CSRGB:
		switch jpeg {
		case domain.CSYCbCr, domain.CSYCCK:
			if c == ConstantsTurbo {
				return sharedYCCTurbo
			}
			return sharedYCCIJG
		case domain.CSBGYCC:
			return sharedBGYCC
		}
	case domain.CSCMYK:
		if jpeg == domain.CSYCCK {
			if c == ConstantsTurbo {
				return sharedYCCTurbo
			}
			return sharedYCCIJG
		}
	}
	return sharedEmptyTables
}

// buildYCCTables builds the standard YCbCr to RGB tables:
//
//	R = Y + 1.402 * (Cr - 128)
//	G = Y - 0.344136286 * (Cb - 128) - 0.714136286 * (Cr - 128)
//	B = Y + 1.772 * (Cb - 128)
func (t *Tables) buildYCCTables() {
	t.alloc()
	crG, cbG := 0.714136286, 0.344136286
	if t.consts == ConstantsTurbo {
		crG, cbG = 0.71414, 0.34414
	}
	for i := 0; i <= domain.MaxJSample; i++ {
		x := int32(i - domain.CenterJSample)
		crR := (fix(1.402)*x + oneHalf) >> scaleBits
		cbB := (fix(1.772)*x + oneHalf) >> scaleBits
		crGVal := (-fix(crG)) * x
		cbGVal := (-fix(cbG))*x + oneHalf
		t.CrR[i] = int(crR)
		t.CbB[i] = int(cbB)
		t.CrG[i] = int(crGVal)
		t.CbG[i] = int(cbGVal)
		t.CrRArr[i] = int16(crR)
		t.CbBArr[i] = int16(cbB)
		t.CrGArr[i] = crGVal
		t.CbGArr[i] = cbGVal
	}
	t.HasYCC = true
}

// buildBigGamutYCCTables builds the wide gamut (bg-sYCC) tables, which use
// twice the standard coefficients.
func (t *Tables) buildBigGamutYCCTables() {
	t.alloc()
	for i := 0; i <= domain.MaxJSample; i++ {
		x := int32(i - domain.CenterJSample)
		crR := (fix(2.804)*x + oneHalf) >> scaleBits
		cbB := (fix(3.544)*x + oneHalf) >> scaleBits
		crGVal := (-fix(1.428272572)) * x
		cbGVal := (-fix(0.688272572))*x + oneHalf
		t.CrR[i] = int(crR)
		t.CbB[i] = int(cbB)
		t.CrG[i] = int(crGVal)
		t.CbG[i] = int(cbGVal)
		t.CrRArr[i] = int16(crR)
		t.CbBArr[i] = int16(cbB)
		t.CrGArr[i] = crGVal
		t.CbGArr[i] = cbGVal
	}
	t.HasYCC = true
}

// buildRGBYTables builds the RGB to luma tables:
// Y = 0.299 * R + 0.587 * G + 0.114 * B.
func (t *Tables) buildRGBYTables() {
	t.RY = make([]int32, domain.MaxJSample+1)
	t.GY = make([]int32, domain.MaxJSample+1)
	t.BY = make([]int32, domain.MaxJSample+1)
	for i := int32(0); i <= domain.MaxJSample; i++ {
		t.RY[i] = fix(0.299) * i
		t.GY[i] = fix(0.587) * i
		t.BY[i] = fix(0.114)*i + oneHalf
	}
}

func (t *Tables) alloc() {
	t.CrR = make([]int, domain.MaxJSample+1)
	t.CbB = make([]int, domain.MaxJSample+1)
	t.CrG = make([]int, domain.MaxJSample+1)
	t.CbG = make([]int, domain.MaxJSample+1)
}
