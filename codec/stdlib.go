package codec

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math"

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
func (d *stdlibDecoder) plan(data []byte, opts []djpeg.Option) (*portable.Info, djpeg.PixelFormat, djpeg.Options, error) {
	info, err := portable.Scan(data)
	if err != nil {
		return nil, djpeg.PixelFormatUnknown, djpeg.Options{}, err
	}
	o := portable.ResolveOptions(portable.Merge(d.defaults, opts))
	f, err := info.PlanFormat(&o)
	if err != nil {
		return nil, djpeg.PixelFormatUnknown, o, err
	}
	if info.Arithmetic {
		return nil, djpeg.PixelFormatUnknown, o, fmt.Errorf("%w: image/jpeg cannot decode arithmetic coding", djpeg.ErrUnsupported)
	}
	if len(info.Components) == 4 && !info.SawAdobe {
		return nil, djpeg.PixelFormatUnknown, o, fmt.Errorf("%w: image/jpeg needs an Adobe APP14 marker for 4-component images", djpeg.ErrUnsupported)
	}
	return info, f, o, nil
}

func (d *stdlibDecoder) DecodeConfig(r io.Reader, opts ...djpeg.Option) (djpeg.Config, error) {
	data, err := portable.ReadAll(r)
	if err != nil {
		return djpeg.Config{}, err
	}
	info, f, _, err := d.plan(data, opts)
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
	info, want, o, err := d.plan(data, opts)
	if err != nil {
		return nil, err
	}
	if o.MaxMemoryBytes > 0 {
		ch := int64(want.Channels())
		if ch > 0 {
			if int64(info.Width) > math.MaxInt64/ch || int64(info.Height) > math.MaxInt64/(int64(info.Width)*ch) {
				return nil, fmt.Errorf("%w: decoded image exceeds max memory %d", djpeg.ErrMemoryLimit, o.MaxMemoryBytes)
			}
			est := int64(info.Width) * int64(info.Height) * ch
			if est > o.MaxMemoryBytes || int64(len(data)) > o.MaxMemoryBytes {
				return nil, fmt.Errorf("%w: decoded image needs at least %d bytes, limit is %d", djpeg.ErrMemoryLimit, est, o.MaxMemoryBytes)
			}
		}
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		var ue jpeg.UnsupportedError
		if errors.As(err, &ue) {
			return nil, fmt.Errorf("%w: %w", djpeg.ErrUnsupported, err)
		}
		return nil, fmt.Errorf("%w: %w", djpeg.ErrInvalidJPEG, err)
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
	if raster.Rect.Dx() != info.Width || raster.Rect.Dy() != info.Height {
		return nil, fmt.Errorf("%w: image/jpeg size mismatch", djpeg.ErrInvalidJPEG)
	}
	if raster.Format == djpeg.PixelFormatCMYK32 {
		// image/jpeg returns "true" CMYK (255 = full ink) by undoing the Adobe
		// inversion. Restore the libjpeg raw polarity used by every backend.
		portable.InvertSamples(raster.Pix)
	}
	return portable.ConvertRaster(raster, want)
}
