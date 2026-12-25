package portable

import (
	"fmt"
	"image"
	"image/color"

	djpeg "github.com/dh-kam/djpeg-go"
)

func checkRasterBounds(src *djpeg.Raster) (w, h, ch int, err error) {
	if src == nil {
		return 0, 0, 0, fmt.Errorf("%w: nil raster", djpeg.ErrInvalidOption)
	}
	w, h = src.Rect.Dx(), src.Rect.Dy()
	ch = src.Format.Channels()
	if w < 0 || h < 0 || ch <= 0 {
		return 0, 0, 0, fmt.Errorf("%w: invalid raster dimensions or format %s", djpeg.ErrInvalidOption, src.Format)
	}
	if w == 0 || h == 0 {
		return w, h, ch, nil
	}
	maxInt := int(^uint(0) >> 1)
	if w > maxInt/ch {
		return 0, 0, 0, fmt.Errorf("%w: raster row width overflow", djpeg.ErrMemoryLimit)
	}
	rowBytes := w * ch
	if src.Stride < rowBytes {
		return 0, 0, 0, fmt.Errorf("%w: raster stride %d smaller than row bytes %d", djpeg.ErrInvalidOption, src.Stride, rowBytes)
	}
	if h-1 > (len(src.Pix)-rowBytes)/src.Stride || len(src.Pix) < rowBytes {
		return 0, 0, 0, fmt.Errorf("%w: raster buffer too short", djpeg.ErrInvalidOption)
	}
	return w, h, ch, nil
}

// ConvertRaster converts a native raster (Gray8, RGB24 or CMYK32) to the
// wanted format. Only the conversions allowed by Info.PlanFormat are
// implemented: Gray8 <-> RGB24.
func ConvertRaster(src *djpeg.Raster, want djpeg.PixelFormat) (*djpeg.Raster, error) {
	if src == nil {
		return nil, fmt.Errorf("%w: nil raster", djpeg.ErrInvalidOption)
	}
	if src.Format == want {
		return src, nil
	}
	if !((src.Format == djpeg.PixelFormatGray8 && want == djpeg.PixelFormatRGB24) ||
		(src.Format == djpeg.PixelFormatRGB24 && want == djpeg.PixelFormatGray8)) {
		return nil, fmt.Errorf("%w: converting %s to %s", djpeg.ErrUnsupported, src.Format, want)
	}
	w, h, _, err := checkRasterBounds(src)
	if err != nil {
		return nil, err
	}
	dst := djpeg.NewRaster(w, h, want)
	if dst == nil || (w > 0 && h > 0 && dst.Format == djpeg.PixelFormatUnknown) {
		return nil, fmt.Errorf("%w: raster dimensions %dx%d overflow", djpeg.ErrMemoryLimit, w, h)
	}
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

func checkImagePlane(pixLen, stride, w, h, bpp int) error {
	if w == 0 || h == 0 {
		return nil
	}
	maxInt := int(^uint(0) >> 1)
	if w > maxInt/bpp {
		return fmt.Errorf("%w: image row width overflow", djpeg.ErrMemoryLimit)
	}
	rowBytes := w * bpp
	if stride < rowBytes || pixLen < rowBytes || h-1 > (pixLen-rowBytes)/stride {
		return fmt.Errorf("%w: invalid image buffer bounds", djpeg.ErrInvalidJPEG)
	}
	return nil
}

// RasterFromImage converts a decoded standard-library image into a native
// Raster. CMYK data is returned with true polarity (as image/jpeg produces
// it); the caller decides whether to flip it to libjpeg raw polarity.
func RasterFromImage(img image.Image) (*djpeg.Raster, error) {
	if img == nil {
		return nil, fmt.Errorf("%w: nil image", djpeg.ErrInvalidOption)
	}
	switch m := img.(type) {
	case *image.Gray:
		if m == nil {
			return nil, fmt.Errorf("%w: nil *image.Gray", djpeg.ErrInvalidOption)
		}
		b := m.Bounds()
		w, h := b.Dx(), b.Dy()
		if err := checkImagePlane(len(m.Pix), m.Stride, w, h, 1); err != nil {
			return nil, err
		}
		out := djpeg.NewRaster(w, h, djpeg.PixelFormatGray8)
		if out == nil || (w > 0 && h > 0 && out.Format == djpeg.PixelFormatUnknown) {
			return nil, fmt.Errorf("%w: raster dimensions %dx%d overflow", djpeg.ErrMemoryLimit, w, h)
		}
		for y := 0; y < h; y++ {
			copy(out.Pix[y*out.Stride:y*out.Stride+w], m.Pix[y*m.Stride:y*m.Stride+w])
		}
		return out, nil
	case *image.YCbCr:
		if m == nil {
			return nil, fmt.Errorf("%w: nil *image.YCbCr", djpeg.ErrInvalidOption)
		}
		b := m.Bounds()
		w, h := b.Dx(), b.Dy()
		if w > 0 && h > 0 {
			lastY := m.YOffset(b.Max.X-1, b.Max.Y-1)
			lastC := m.COffset(b.Max.X-1, b.Max.Y-1)
			if m.YOffset(b.Min.X, b.Min.Y) < 0 || lastY < 0 || lastY >= len(m.Y) ||
				m.COffset(b.Min.X, b.Min.Y) < 0 || lastC < 0 || lastC >= len(m.Cb) || lastC >= len(m.Cr) {
				return nil, fmt.Errorf("%w: invalid YCbCr buffer bounds", djpeg.ErrInvalidJPEG)
			}
		}
		out := djpeg.NewRaster(w, h, djpeg.PixelFormatRGB24)
		if out == nil || (w > 0 && h > 0 && out.Format == djpeg.PixelFormatUnknown) {
			return nil, fmt.Errorf("%w: raster dimensions %dx%d overflow", djpeg.ErrMemoryLimit, w, h)
		}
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
		if m == nil {
			return nil, fmt.Errorf("%w: nil *image.RGBA", djpeg.ErrInvalidOption)
		}
		b := m.Bounds()
		w, h := b.Dx(), b.Dy()
		if err := checkImagePlane(len(m.Pix), m.Stride, w, h, 4); err != nil {
			return nil, err
		}
		out := djpeg.NewRaster(w, h, djpeg.PixelFormatRGB24)
		if out == nil || (w > 0 && h > 0 && out.Format == djpeg.PixelFormatUnknown) {
			return nil, fmt.Errorf("%w: raster dimensions %dx%d overflow", djpeg.ErrMemoryLimit, w, h)
		}
		for y := 0; y < h; y++ {
			s := m.Pix[y*m.Stride : y*m.Stride+4*w]
			d := out.Pix[y*out.Stride : y*out.Stride+3*w]
			for x := 0; x < w; x++ {
				d[3*x], d[3*x+1], d[3*x+2] = s[4*x], s[4*x+1], s[4*x+2]
			}
		}
		return out, nil
	case *image.CMYK:
		if m == nil {
			return nil, fmt.Errorf("%w: nil *image.CMYK", djpeg.ErrInvalidOption)
		}
		b := m.Bounds()
		w, h := b.Dx(), b.Dy()
		if err := checkImagePlane(len(m.Pix), m.Stride, w, h, 4); err != nil {
			return nil, err
		}
		out := djpeg.NewRaster(w, h, djpeg.PixelFormatCMYK32)
		if out == nil || (w > 0 && h > 0 && out.Format == djpeg.PixelFormatUnknown) {
			return nil, fmt.Errorf("%w: raster dimensions %dx%d overflow", djpeg.ErrMemoryLimit, w, h)
		}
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
	if m == nil {
		return nil
	}
	b := m.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 0 || h < 0 {
		return nil
	}
	if w > 0 && h > 0 {
		if m.YOffset(b.Min.X, b.Min.Y) < 0 || m.YOffset(b.Max.X-1, b.Max.Y-1) >= len(m.Y) {
			return nil
		}
	}
	out := djpeg.NewRaster(w, h, djpeg.PixelFormatGray8)
	if out == nil || (w > 0 && h > 0 && out.Format == djpeg.PixelFormatUnknown) {
		return nil
	}
	for y := 0; y < h; y++ {
		yi := m.YOffset(b.Min.X, b.Min.Y+y)
		if yi < 0 || yi+w > len(m.Y) {
			return nil
		}
		copy(out.Pix[y*out.Stride:y*out.Stride+w], m.Y[yi:yi+w])
	}
	return out
}
