package domain

// ColorSpace identifies a JPEG sample color space (J_COLOR_SPACE).
type ColorSpace int

const (
	CSUnknown   ColorSpace = iota
	CSGrayScale            // monochrome
	CSRGB                  // red/green/blue, standard RGB (sRGB)
	CSYCbCr                // Y/Cb/Cr (also known as YUV)
	CSCMYK                 // C/M/Y/K
	CSYCCK                 // Y/Cb/Cr/K
	CSBGRGB                // big gamut red/green/blue
	CSBGYCC                // big gamut Y/Cb/Cr
)

// ColorTransform selects an inverse transform for RGB-style data.
// CTAuto is a sentinel used by callers to clear an explicit override and use
// the stream's inferred transform.
type ColorTransform int

const (
	CTAuto          ColorTransform = -1
	CTNone          ColorTransform = 0
	CTSubtractGreen ColorTransform = 1
)

// IDCTMethod selects the inverse DCT algorithm family.
type IDCTMethod int

const (
	IDCTISlow IDCTMethod = iota // accurate integer
	IDCTIFast                   // fast integer
	IDCTFloat                   // floating point
)

// DitherMode selects the dithering applied by color quantization.
type DitherMode int

const (
	DitherNone DitherMode = iota
	DitherOrdered
	DitherFS
)

// Components returns the number of components a color space carries, or 0 for
// CSUnknown.
func (c ColorSpace) Components() int {
	switch c {
	case CSGrayScale:
		return 1
	case CSRGB, CSYCbCr, CSBGRGB, CSBGYCC:
		return 3
	case CSCMYK, CSYCCK:
		return 4
	default:
		return 0
	}
}
