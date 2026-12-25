package domain

// NormalizeConversion applies the defaults the pipeline uses when a color
// space is unknown: YCbCr for the JPEG samples and RGB for the output.
func NormalizeConversion(jpeg, out ColorSpace) (ColorSpace, ColorSpace) {
	switch jpeg {
	case CSGrayScale, CSYCbCr, CSRGB, CSCMYK, CSYCCK, CSBGRGB, CSBGYCC:
	default:
		jpeg = CSYCbCr
	}
	switch out {
	case CSGrayScale, CSRGB, CSYCbCr, CSBGRGB, CSBGYCC, CSCMYK, CSYCCK:
	default:
		out = CSRGB
	}
	return jpeg, out
}

// ChromaNeeded reports whether the second and further components must be
// decoded to convert color space jpeg to out. Luma-only output ignores chroma.
func ChromaNeeded(jpeg, out ColorSpace) bool {
	jpeg, out = NormalizeConversion(jpeg, out)
	if out != CSGrayScale {
		return true
	}
	switch jpeg {
	case CSGrayScale, CSYCbCr, CSBGYCC:
		return false
	}
	return true
}

// ConversionSupported reports whether samples of numComponents components in
// color space jpeg can be converted to color space out.
func ConversionSupported(numComponents int, jpeg, out ColorSpace) bool {
	switch numComponents {
	case 1:
		switch out {
		case CSGrayScale, CSRGB:
			return jpeg == CSGrayScale || jpeg == CSUnknown
		default:
			return false
		}
	case 3:
		switch out {
		case CSGrayScale:
			return jpeg == CSYCbCr || jpeg == CSBGYCC || jpeg == CSRGB || jpeg == CSBGRGB
		case CSRGB:
			return jpeg == CSYCbCr || jpeg == CSBGYCC || jpeg == CSRGB
		case CSYCbCr:
			return jpeg == CSYCbCr
		case CSBGRGB:
			return jpeg == CSBGRGB
		case CSBGYCC:
			return jpeg == CSBGYCC
		default:
			return false
		}
	case 4:
		switch out {
		case CSCMYK:
			return jpeg == CSCMYK || jpeg == CSYCCK
		case CSYCCK:
			return jpeg == CSYCCK
		case CSRGB, CSGrayScale:
			return jpeg == CSCMYK || jpeg == CSYCCK
		default:
			return false
		}
	default:
		return false
	}
}

// DefaultOutputColorSpace returns the color space samples of color space in
// are converted to unless the caller asks for another one, and false when in
// has no defined default.
func DefaultOutputColorSpace(in ColorSpace) (ColorSpace, bool) {
	switch in {
	case CSGrayScale:
		return CSGrayScale, true
	case CSRGB, CSYCbCr, CSBGYCC:
		return CSRGB, true
	case CSBGRGB:
		return CSBGRGB, true
	case CSCMYK, CSYCCK:
		return CSCMYK, true
	default:
		return CSUnknown, false
	}
}

// InferJPEGColorSpace infers the JPEG sample color space from SOF component IDs
// and JFIF/Adobe APP14 marker presence, matching libjpeg's
// default_decompress_parms() heuristic.
func InferJPEGColorSpace(compIDs []int, sawJFIF, sawAdobe bool, adobeTransform uint8) ColorSpace {
	switch len(compIDs) {
	case 1:
		return CSGrayScale
	case 3:
		cid0, cid1, cid2 := compIDs[0], compIDs[1], compIDs[2]
		switch {
		case cid0 == 0x01 && cid1 == 0x02 && cid2 == 0x03:
			return CSYCbCr
		case cid0 == 0x01 && cid1 == 0x22 && cid2 == 0x23:
			return CSBGYCC
		case cid0 == 'R' && cid1 == 'G' && cid2 == 'B':
			return CSRGB
		case cid0 == 'r' && cid1 == 'g' && cid2 == 'b':
			return CSBGRGB
		case sawJFIF:
			return CSYCbCr
		case sawAdobe && adobeTransform == 0:
			return CSRGB
		default:
			return CSYCbCr
		}
	case 4:
		cid0, cid1, cid2, cid3 := compIDs[0], compIDs[1], compIDs[2], compIDs[3]
		switch {
		case cid0 == 0x01 && cid1 == 0x02 && cid2 == 0x03 && cid3 == 0x04:
			return CSYCCK
		case cid0 == 'C' && cid1 == 'M' && cid2 == 'Y' && cid3 == 'K':
			return CSCMYK
		case sawAdobe && adobeTransform == 0:
			return CSCMYK
		case sawAdobe:
			return CSYCCK
		default:
			return CSCMYK
		}
	default:
		return CSUnknown
	}
}
