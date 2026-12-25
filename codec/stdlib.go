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
func (d *stdlibDecoder) plan(data []byte, o *djpeg.Options) (*portable.Info, djpeg.PixelFormat, error) {
	if err := portable.ValidateOptions(o); err != nil {
		return nil, djpeg.PixelFormatUnknown, err
	}
	info, err := portable.Scan(data)
	if err != nil {
		return nil, djpeg.PixelFormatUnknown, err
	}
	f, err := info.PlanFormat(o)
	if err != nil {
		return nil, djpeg.PixelFormatUnknown, err
	}
	if info.Arithmetic {
		return nil, djpeg.PixelFormatUnknown, fmt.Errorf("%w: image/jpeg cannot decode arithmetic coding", djpeg.ErrUnsupported)
	}
	if len(info.Components) == 4 && !info.SawAdobe {
		return nil, djpeg.PixelFormatUnknown, fmt.Errorf("%w: image/jpeg needs an Adobe APP14 marker for 4-component images", djpeg.ErrUnsupported)
	}
	if info.StdlibColorSpaceConflict() {
		return nil, djpeg.PixelFormatUnknown, fmt.Errorf("%w: image/jpeg color space inference conflicts with component IDs/markers", djpeg.ErrUnsupported)
	}
	return info, f, nil
}

func (d *stdlibDecoder) resolveAndRead(r io.Reader, opts []djpeg.Option) ([]byte, djpeg.Options, error) {
	o := portable.ResolveOptions(portable.Merge(d.defaults, opts))
	if o.Context != nil {
		if err := o.Context.Err(); err != nil {
			return nil, o, err
		}
	}
	if err := portable.ValidateOptions(&o); err != nil {
		return nil, o, err
	}
	data, err := portable.ReadAllContextLimit(o.Context, r, o.MaxMemoryBytes)
	if err != nil {
		return nil, o, err
	}
	return data, o, nil
}

func (d *stdlibDecoder) DecodeConfig(r io.Reader, opts ...djpeg.Option) (djpeg.Config, error) {
	data, o, err := d.resolveAndRead(r, opts)
	if err != nil {
		return djpeg.Config{}, err
	}
	info, f, err := d.plan(data, &o)
	if err != nil {
		return djpeg.Config{}, err
	}
	return info.Config(f), nil
}

// estimateStdlibPeakBytes conservatively estimates peak memory held across
// input bytes, image/jpeg's decoded image (and progressive coefficient buffer),
// RasterFromImage, and any ConvertRaster pass.
func estimateStdlibPeakBytes(info *portable.Info, want djpeg.PixelFormat, inputBytes int64) (int64, bool) {
	w, h := int64(info.Width), int64(info.Height)
	if w <= 0 || h <= 0 {
		return inputBytes, true
	}
	if w > math.MaxInt64/h {
		return 0, false
	}
	pixels := w * h
	numComps := int64(len(info.Components))
	if numComps <= 0 {
		numComps = 1
	}

	// Factor of pixels simultaneously live during image/jpeg.Decode + conversion:
	// - image/jpeg decoded buffer (YCbCr up to 3x, RGB -> RGBA+YCbCr up to 7x, CMYK up to 4x, Gray 1x)
	// - progressive progCoeffs (2 bytes * numComps per pixel)
	// - RasterFromImage output (nativeCh, or 1 for GrayFromYCbCr)
	// - ConvertRaster output if converting between Gray8 and RGB24
	var factor int64
	nativeCh := numComps
	switch numComps {
	case 1:
		factor = 1 // *image.Gray
	case 3:
		if info.Config(want).InputColorSpace == djpeg.ColorSpaceRGB {
			factor = 7 // d.img3 (3x) + convertToRGB *image.RGBA (4x)
		} else {
			factor = 3 // *image.YCbCr (up to 4:4:4)
		}
	case 4:
		factor = 4 // *image.CMYK
	default:
		factor = numComps
	}
	if info.Progressive() {
		factor += 2 * numComps
	}
	wantCh := int64(want.Channels())
	if numComps == 3 && info.Config(want).InputColorSpace == djpeg.ColorSpaceYCbCr && want == djpeg.PixelFormatGray8 {
		// GrayFromYCbCr allocates 1x directly without RGB24 intermediate.
		factor += 1
	} else {
		factor += nativeCh
		if wantCh > 0 && wantCh != nativeCh {
			factor += wantCh
		}
	}
	if factor <= 0 || pixels > (math.MaxInt64-inputBytes)/factor {
		return 0, false
	}
	return inputBytes + pixels*factor, true
}

func (d *stdlibDecoder) DecodeRaster(r io.Reader, opts ...djpeg.Option) (*djpeg.Raster, error) {
	data, o, err := d.resolveAndRead(r, opts)
	if err != nil {
		return nil, err
	}
	info, want, err := d.plan(data, &o)
	if err != nil {
		return nil, err
	}
	if o.MaxMemoryBytes > 0 {
		est, ok := estimateStdlibPeakBytes(info, want, int64(len(data)))
		if !ok || est > o.MaxMemoryBytes {
			return nil, fmt.Errorf("%w: stdlib decode needs ~%d bytes (input %d), limit is %d", djpeg.ErrMemoryLimit, est, len(data), o.MaxMemoryBytes)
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
		if raster == nil {
			return nil, fmt.Errorf("%w: failed to extract luma plane", djpeg.ErrInvalidJPEG)
		}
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
