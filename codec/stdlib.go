package codec

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"io"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/internal/portable"
)

// stdlibDecoder wraps Go's image/jpeg.
//
// It ignores pure quality options (IDCT method, upsampling, compatibility
// profile) and fails with djpeg.ErrUnsupported for options that change the
// data layout. Arithmetic coding, 12-bit samples and four-component images
// without an Adobe APP14 marker are not decodable by image/jpeg and are
// reported as djpeg.ErrUnsupported as well.
type stdlibDecoder struct {
	defaults []djpeg.Option
}

// plan scans the header and validates that image/jpeg can honor the request.
func (d *stdlibDecoder) plan(data []byte, opts []djpeg.Option) (*portable.Info, djpeg.PixelFormat, error) {
	info, err := portable.Scan(data)
	if err != nil {
		return nil, djpeg.PixelFormatUnknown, err
	}
	o := portable.ResolveOptions(portable.Merge(d.defaults, opts))
	f, err := info.PlanFormat(&o)
	if err != nil {
		return nil, djpeg.PixelFormatUnknown, err
	}
	if info.Arithmetic {
		return nil, djpeg.PixelFormatUnknown, fmt.Errorf("%w: image/jpeg cannot decode arithmetic coding", djpeg.ErrUnsupported)
	}
	if len(info.Components) == 4 && !info.SawAdobe {
		return nil, djpeg.PixelFormatUnknown, fmt.Errorf("%w: image/jpeg needs an Adobe APP14 marker for 4-component images", djpeg.ErrUnsupported)
	}
	return info, f, nil
}

func (d *stdlibDecoder) DecodeConfig(r io.Reader, opts ...djpeg.Option) (djpeg.Config, error) {
	data, err := portable.ReadAll(r)
	if err != nil {
		return djpeg.Config{}, err
	}
	info, f, err := d.plan(data, opts)
	if err != nil {
		return djpeg.Config{}, err
	}
	return info.Config(f), nil
}

func (d *stdlibDecoder) DecodeRaster(r io.Reader, opts ...djpeg.Option) (*djpeg.Raster, error) {
	data, err := portable.ReadAll(r)
	if err != nil {
		return nil, err
	}
	info, want, err := d.plan(data, opts)
	if err != nil {
		return nil, err
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", djpeg.ErrInvalidJPEG, err)
	}
	var raster *djpeg.Raster
	if ycc, ok := img.(*image.YCbCr); ok && want == djpeg.PixelFormatGray8 {
		// Like libjpeg, grayscale output of a YCbCr JPEG is the Y plane.
		raster = portable.GrayFromYCbCr(ycc)
	} else {
		raster, err = portable.RasterFromImage(img)
	}
	if err != nil {
		return nil, err
	}
	if raster.Format != djpeg.PixelFormatCMYK32 && raster.Rect.Dx() != info.Width {
		return nil, fmt.Errorf("%w: image/jpeg size mismatch", djpeg.ErrInvalidJPEG)
	}
	if raster.Format == djpeg.PixelFormatCMYK32 {
		// image/jpeg returns "true" CMYK (255 = full ink) by undoing the Adobe
		// inversion. Restore the libjpeg raw polarity used by every backend.
		portable.InvertSamples(raster.Pix)
	}
	return portable.ConvertRaster(raster, want)
}
