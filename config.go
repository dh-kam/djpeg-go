package djpeg

import (
	"image"
	"image/color"

	internaldecoder "github.com/dh-kam/djpeg-go/internal/decoder"
	"github.com/dh-kam/djpeg-go/internal/domain"
)

// Config describes decoded raster metadata.
type Config struct {
	Width             int
	Height            int
	Components        int
	Stride            int
	PixelFormat       PixelFormat
	ColorSpace        ColorSpace
	ImageWidth        int
	ImageHeight       int
	InputComponents   int
	InputColorSpace   ColorSpace
	DataPrecision     int
	MaxHSampFactor    int
	MaxVSampFactor    int
	MinDCTHScaledSize int
	MinDCTVScaledSize int
	BlockSize         int
	ScaleNum          uint
	ScaleDenom        uint
	Baseline          bool
	Progressive       bool
	Arithmetic        bool
	HasMultipleScans  bool
	InputComplete     bool
	SawJFIFMarker     bool
	JFIFMajorVersion  uint8
	JFIFMinorVersion  uint8
	DensityUnit       uint8
	XDensity          uint16
	YDensity          uint16
	SawAdobeMarker    bool
	AdobeTransform    uint8
	RecOutbufHeight   int
	Quantized         bool
	DesiredNumColors  int
	ActualNumColors   int
	RawDataOut        bool
	BufferedImage     bool
	OutputGamma       float64
	DoBlockSmoothing  bool
	CCIR601Sampling   bool
	Scan              ScanParameters
}

// ImageConfig converts Config to the standard image.Config type.
func (c Config) ImageConfig() image.Config {
	return image.Config{
		ColorModel: c.ColorModel(),
		Width:      c.Width,
		Height:     c.Height,
	}
}

// ColorModel returns the standard color model for the decoded pixels.
func (c Config) ColorModel() color.Model {
	switch c.PixelFormat {
	case PixelFormatGray8:
		return color.GrayModel
	case PixelFormatCMYK32, PixelFormatYCCK32:
		return color.CMYKModel
	case PixelFormatIndexed8:
		switch c.ColorSpace {
		case ColorSpaceGray:
			return color.GrayModel
		case ColorSpaceCMYK, ColorSpaceYCCK:
			return color.CMYKModel
		}
	default:
		return color.RGBAModel
	}
	return color.RGBAModel
}

func convertScanParameters(scan internaldecoder.ScanParameters) ScanParameters {
	return ScanParameters{
		ComponentsInScan:    scan.ComponentsInScan,
		MCUsPerRow:          scan.MCUsPerRow,
		MCURowsInScan:       scan.MCURowsInScan,
		BlocksInMCU:         scan.BlocksInMCU,
		SpectralStart:       scan.SpectralStart,
		SpectralEnd:         scan.SpectralEnd,
		ApproxHigh:          scan.ApproxHigh,
		ApproxLow:           scan.ApproxLow,
		LimitingSpectralEnd: scan.LimitingSpectralEnd,
	}
}

func configFromHeader(width, height, inputComponents int, inputCS domain.ColorSpace) Config {
	inputColorSpace := colorSpaceFromMarker(inputCS)
	pixelFormat := PixelFormatUnknown
	outputColorSpace := ColorSpaceUnknown
	switch {
	case inputComponents == 1 || inputCS == domain.CSGrayScale:
		pixelFormat = PixelFormatGray8
		outputColorSpace = ColorSpaceGray
	case inputComponents == 3 && inputCS == domain.CSBGRGB:
		pixelFormat = PixelFormatRGB24
		outputColorSpace = ColorSpaceBigGamutRGB
	case inputComponents == 3:
		pixelFormat = PixelFormatRGB24
		outputColorSpace = ColorSpaceRGB
	case inputComponents == 4 || inputCS == domain.CSCMYK || inputCS == domain.CSYCCK:
		pixelFormat = PixelFormatCMYK32
		outputColorSpace = ColorSpaceCMYK
	}
	components := pixelFormat.Channels()
	return Config{
		Width:           width,
		Height:          height,
		Components:      components,
		Stride:          width * components,
		PixelFormat:     pixelFormat,
		ColorSpace:      outputColorSpace,
		InputComponents: inputComponents,
		InputColorSpace: inputColorSpace,
		RecOutbufHeight: 1,
	}
}

func configFromOutput(dec engine) Config {
	pixelFormat := PixelFormatUnknown
	outCS := dec.OutColorSpace()
	outComps := dec.OutputComponents()
	colorSpace := colorSpaceFromMarker(outCS)
	switch {
	case outComps == 1 || outCS == domain.CSGrayScale:
		pixelFormat = PixelFormatGray8
		colorSpace = ColorSpaceGray
	case outCS == domain.CSYCbCr && (outComps == 3 || outComps == 0):
		pixelFormat = PixelFormatYCbCr24
		colorSpace = ColorSpaceYCbCr
	case outCS == domain.CSBGYCC && (outComps == 3 || outComps == 0):
		pixelFormat = PixelFormatBigGamutYCbCr24
		colorSpace = ColorSpaceBigGamutYCbCr
	case outCS == domain.CSBGRGB && (outComps == 3 || outComps == 0):
		pixelFormat = PixelFormatRGB24
		colorSpace = ColorSpaceBigGamutRGB
	case outCS == domain.CSRGB && (outComps == 3 || outComps == 0):
		pixelFormat = PixelFormatRGB24
		colorSpace = ColorSpaceRGB
	case outComps == 3 && outCS == domain.CSUnknown:
		pixelFormat = PixelFormatRGB24
		colorSpace = ColorSpaceRGB
	case outComps == 4 || outCS == domain.CSCMYK || outCS == domain.CSYCCK:
		if outCS == domain.CSYCCK {
			pixelFormat = PixelFormatYCCK32
			colorSpace = ColorSpaceYCCK
		} else {
			pixelFormat = PixelFormatCMYK32
			colorSpace = ColorSpaceCMYK
		}
	}
	components := pixelFormat.Channels()
	return Config{
		Width:           dec.OutputWidth(),
		Height:          dec.OutputHeight(),
		Components:      components,
		Stride:          dec.OutputWidth() * components,
		PixelFormat:     pixelFormat,
		ColorSpace:      colorSpace,
		InputColorSpace: colorSpaceFromMarker(dec.JPEGColorSpace()),
		RecOutbufHeight: dec.RecommendedOutputBufferHeight(),
	}
}

func colorSpaceFromMarker(cs domain.ColorSpace) ColorSpace {
	switch cs {
	case domain.CSGrayScale:
		return ColorSpaceGray
	case domain.CSRGB:
		return ColorSpaceRGB
	case domain.CSYCbCr:
		return ColorSpaceYCbCr
	case domain.CSCMYK:
		return ColorSpaceCMYK
	case domain.CSYCCK:
		return ColorSpaceYCCK
	case domain.CSBGRGB:
		return ColorSpaceBigGamutRGB
	case domain.CSBGYCC:
		return ColorSpaceBigGamutYCbCr
	default:
		return ColorSpaceUnknown
	}
}

func markerColorSpace(cs ColorSpace) domain.ColorSpace {
	switch cs {
	case ColorSpaceGray:
		return domain.CSGrayScale
	case ColorSpaceRGB:
		return domain.CSRGB
	case ColorSpaceYCbCr:
		return domain.CSYCbCr
	case ColorSpaceCMYK:
		return domain.CSCMYK
	case ColorSpaceYCCK:
		return domain.CSYCCK
	case ColorSpaceBigGamutRGB:
		return domain.CSBGRGB
	case ColorSpaceBigGamutYCbCr:
		return domain.CSBGYCC
	default:
		return domain.CSUnknown
	}
}
