package portable

import (
	"fmt"
	"image"
	"image/color"

	djpeg "github.com/dh-kam/djpeg-go"
)

// ConvertRaster converts a native raster (Gray8, RGB24 or CMYK32) to the
// wanted format. Only the conversions allowed by Info.PlanFormat are
// implemented: Gray8 <-> RGB24.
func ConvertRaster(src *djpeg.Raster, want djpeg.PixelFormat) (*djpeg.Raster, error) {
	if src.Format == want {
		return src, nil
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dst := djpeg.NewRaster(w, h, want)
	switch {
	case src.Format == djpeg.PixelFormatGray8 && want == djpeg.PixelFormatRGB24:
		for y := 0; y < h; y++ {
			s := src.Pix[y*src.Stride : y*src.Stride+w]
			d := dst.Pix[y*dst.Stride : y*dst.Stride+3*w]
			for x, v := range s {
				d[3*x], d[3*x+1], d[3*x+2] = v, v, v
			}
		}
	case src.Format == djpeg.PixelFormatRGB24 && want == djpeg.PixelFormatGray8:
		for y := 0; y < h; y++ {
			s := src.Pix[y*src.Stride : y*src.Stride+3*w]
			d := dst.Pix[y*dst.Stride : y*dst.Stride+w]
			for x := range d {
				// libjpeg's rgb_gray_convert weights (16-bit fixed point).
				d[x] = byte((19595*uint32(s[3*x]) + 38470*uint32(s[3*x+1]) + 7471*uint32(s[3*x+2]) + 32768) >> 16)
			}
		}
	default:
		return nil, fmt.Errorf("%w: converting %s to %s", djpeg.ErrUnsupported, src.Format, want)
	}
	return dst, nil
}

// InvertSamples flips every sample (v -> 255-v) in place. It is used to move
// between "true" CMYK (255 = full ink) and Adobe/libjpeg raw CMYK (0 = full
// ink).
func InvertSamples(pix []byte) {
	for i, v := range pix {
		pix[i] = 255 - v
	}
}

// RasterFromImage converts a decoded standard-library image into a native
// Raster. CMYK data is returned with true polarity (as image/jpeg produces
// it); the caller decides whether to flip it to libjpeg raw polarity.
func RasterFromImage(img image.Image) (*djpeg.Raster, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	switch m := img.(type) {
	case *image.Gray:
		out := djpeg.NewRaster(w, h, djpeg.PixelFormatGray8)
		for y := 0; y < h; y++ {
			copy(out.Pix[y*out.Stride:y*out.Stride+w], m.Pix[y*m.Stride:y*m.Stride+w])
		}
		return out, nil
	case *image.YCbCr:
		out := djpeg.NewRaster(w, h, djpeg.PixelFormatRGB24)
		for y := 0; y < h; y++ {
			d := out.Pix[y*out.Stride : y*out.Stride+3*w]
			for x := 0; x < w; x++ {
				yi := m.YOffset(b.Min.X+x, b.Min.Y+y)
				ci := m.COffset(b.Min.X+x, b.Min.Y+y)
				d[3*x], d[3*x+1], d[3*x+2] = color.YCbCrToRGB(m.Y[yi], m.Cb[ci], m.Cr[ci])
			}
		}
		return out, nil
	case *image.RGBA:
		out := djpeg.NewRaster(w, h, djpeg.PixelFormatRGB24)
		for y := 0; y < h; y++ {
			s := m.Pix[y*m.Stride : y*m.Stride+4*w]
			d := out.Pix[y*out.Stride : y*out.Stride+3*w]
			for x := 0; x < w; x++ {
				d[3*x], d[3*x+1], d[3*x+2] = s[4*x], s[4*x+1], s[4*x+2]
			}
		}
		return out, nil
	case *image.CMYK:
		out := djpeg.NewRaster(w, h, djpeg.PixelFormatCMYK32)
		for y := 0; y < h; y++ {
			copy(out.Pix[y*out.Stride:y*out.Stride+4*w], m.Pix[y*m.Stride:y*m.Stride+4*w])
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%w: image/jpeg returned %T", djpeg.ErrUnsupported, img)
	}
}

// GrayFromYCbCr extracts the luma plane of a YCbCr image as a Gray8 raster.
func GrayFromYCbCr(m *image.YCbCr) *djpeg.Raster {
	b := m.Bounds()
	w, h := b.Dx(), b.Dy()
	out := djpeg.NewRaster(w, h, djpeg.PixelFormatGray8)
	for y := 0; y < h; y++ {
		yi := m.YOffset(b.Min.X, b.Min.Y+y)
		copy(out.Pix[y*out.Stride:y*out.Stride+w], m.Y[yi:yi+w])
	}
	return out
}
