package codec

import (
	"bytes"
	"context"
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

var (
	_ configContextBackend = (*stdlibDecoder)(nil)
	_ bytesBackend         = (*stdlibDecoder)(nil)
)

// planInfo validates that image/jpeg can honor the request for an already
// scanned header Info.
func (d *stdlibDecoder) planInfo(info *portable.Info, o *djpeg.Options) (djpeg.PixelFormat, error) {
	if err := portable.ValidateOptions(o); err != nil {
		return djpeg.PixelFormatUnknown, err
	}
	f, err := info.PlanFormat(o)
	if err != nil {
		return djpeg.PixelFormatUnknown, err
	}
	if info.Arithmetic {
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: image/jpeg cannot decode arithmetic coding", djpeg.ErrUnsupported)
	}
	if len(info.Components) == 4 && !info.SawAdobe {
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: image/jpeg needs an Adobe APP14 marker for 4-component images", djpeg.ErrUnsupported)
	}
	if info.HasDuplicateComponentID() {
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: duplicate SOF component identifier", djpeg.ErrInvalidJPEG)
	}
	if info.StdlibColorSpaceConflict() {
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: image/jpeg color space inference conflicts with component IDs/markers", djpeg.ErrUnsupported)
	}
	return f, nil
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
	f, err := d.planInfo(info, o)
	if err != nil {
		return nil, djpeg.PixelFormatUnknown, err
	}
	return info, f, nil
}

func (d *stdlibDecoder) resolveAndRead(ctx context.Context, r io.Reader, opts []djpeg.Option) ([]byte, djpeg.Options, error) {
	o := portable.ResolveOptions(portable.Merge(d.defaults, opts))
	effectiveCtx, stop := mergeContexts(ctx, o.Context)
	defer stop()
	if err := effectiveCtx.Err(); err != nil {
		return nil, o, err
	}
	if err := portable.ValidateOptions(&o); err != nil {
		return nil, o, err
	}
	data, err := portable.ReadAllContextLimit(effectiveCtx, r, o.MaxMemoryBytes)
	if err != nil {
		return nil, o, err
	}
	o.Context = effectiveCtx
	return data, o, nil
}

func (d *stdlibDecoder) DecodeConfig(r io.Reader, opts ...djpeg.Option) (djpeg.Config, error) {
	return d.DecodeConfigContext(context.Background(), r, opts...)
}

func (d *stdlibDecoder) DecodeConfigContext(ctx context.Context, r io.Reader, opts ...djpeg.Option) (djpeg.Config, error) {
	o := portable.ResolveOptions(portable.Merge(d.defaults, opts))
	effectiveCtx, stop := mergeContexts(ctx, o.Context)
	defer stop()
	if err := effectiveCtx.Err(); err != nil {
		return djpeg.Config{}, err
	}
	if err := portable.ValidateOptions(&o); err != nil {
		return djpeg.Config{}, err
	}
	info, err := portable.ScanReader(effectiveCtx, r, o.MaxMemoryBytes)
	if err != nil {
		return djpeg.Config{}, err
	}
	f, err := d.planInfo(info, &o)
	if err != nil {
		return djpeg.Config{}, err
	}
	return info.Config(f), nil
}

func (d *stdlibDecoder) DecodeConfigBytes(ctx context.Context, data []byte, opts ...djpeg.Option) (djpeg.Config, error) {
	o := portable.ResolveOptions(portable.Merge(d.defaults, opts))
	effectiveCtx, stop := mergeContexts(ctx, o.Context)
	defer stop()
	if err := effectiveCtx.Err(); err != nil {
		return djpeg.Config{}, err
	}
	info, f, err := d.plan(data, &o)
	if err != nil {
		return djpeg.Config{}, err
	}
	return info.Config(f), nil
}

func checkedAdd64(a, b int64) (int64, bool) {
	if b < 0 || a < 0 || a > math.MaxInt64-b {
		return 0, false
	}
	return a + b, true
}

func checkedMul64(a, b int64) (int64, bool) {
	if a < 0 || b < 0 {
		return 0, false
	}
	if a == 0 || b == 0 {
		return 0, true
	}
	if a > math.MaxInt64/b {
		return 0, false
	}
	return a * b, true
}

// estimateStdlibPeakBytes conservatively estimates peak memory held across
// input bytes, Go image/jpeg's MCU-padded decoded planes, progressive
// [64]int32 coefficient buffers, convertToRGB / applyBlack intermediates,
// RasterFromImage, and any ConvertRaster pass.
func estimateStdlibPeakBytes(info *portable.Info, want djpeg.PixelFormat, inputBytes int64) (int64, bool) {
	w, h := int64(info.Width), int64(info.Height)
	if w <= 0 || h <= 0 {
		return inputBytes, true
	}
	pixels, ok := checkedMul64(w, h)
	if !ok {
		return 0, false
	}
	numComps := len(info.Components)
	if numComps <= 0 {
		numComps = 1
	}

	// Mirror Go stdlib image/jpeg/scan.go makeImg & processSOS MCU padding.
	h0, v0 := int64(1), int64(1)
	if numComps > 1 {
		ch, cv := info.ComponentSampling(0)
		if ch > 0 {
			h0 = int64(ch)
		}
		if cv > 0 {
			v0 = int64(cv)
		}
	}
	mcuW := 8 * h0
	mcuH := 8 * v0
	mxx := (w + mcuW - 1) / mcuW
	myy := (h + mcuH - 1) / mcuH
	paddedW, ok := checkedMul64(mcuW, mxx)
	if !ok {
		return 0, false
	}
	paddedH, ok := checkedMul64(mcuH, myy)
	if !ok {
		return 0, false
	}
	paddedY, ok := checkedMul64(paddedW, paddedH)
	if !ok {
		return 0, false
	}

	var peak int64 = inputBytes

	// 1. Go image/jpeg decoded plane allocations (makeImg + convertToRGB / applyBlack).
	switch numComps {
	case 1:
		// *image.Gray (padded 8*mxx x 8*myy)
		if peak, ok = checkedAdd64(peak, paddedY); !ok {
			return 0, false
		}
	case 3:
		// *image.YCbCr: Y plane + 2 chroma planes sized by component 1 sampling.
		h1, v1 := info.ComponentSampling(1)
		if h1 <= 0 {
			h1 = 1
		}
		if v1 <= 0 {
			v1 = 1
		}
		cPlaneW, ok := checkedMul64(8*int64(h1), mxx)
		if !ok {
			return 0, false
		}
		cPlaneH, ok := checkedMul64(8*int64(v1), myy)
		if !ok {
			return 0, false
		}
		cPlane, ok := checkedMul64(cPlaneW, cPlaneH)
		if !ok {
			return 0, false
		}
		chromaBytes, ok := checkedMul64(cPlane, 2)
		if !ok {
			return 0, false
		}
		if peak, ok = checkedAdd64(peak, paddedY); !ok {
			return 0, false
		}
		if peak, ok = checkedAdd64(peak, chromaBytes); !ok {
			return 0, false
		}
		// RGB 3-component JPEGs also allocate *image.RGBA (4x w*h) inside convertToRGB
		// while d.img3 is still live.
		if info.InputColorSpace() == djpeg.ColorSpaceRGB {
			rgbaBytes, ok := checkedMul64(pixels, 4)
			if !ok {
				return 0, false
			}
			if peak, ok = checkedAdd64(peak, rgbaBytes); !ok {
				return 0, false
			}
		}
	case 4:
		// *image.YCbCr (d.img3) + d.blackPix + applyBlack's *image.CMYK/*image.RGBA (4x w*h)
		// are all simultaneously live during applyBlack().
		h1, v1 := info.ComponentSampling(1)
		if h1 <= 0 {
			h1 = 1
		}
		if v1 <= 0 {
			v1 = 1
		}
		h3, v3 := info.ComponentSampling(3)
		if h3 <= 0 {
			h3 = 1
		}
		if v3 <= 0 {
			v3 = 1
		}
		cPlane, ok := checkedMul64(8*int64(h1)*mxx, 8*int64(v1)*myy)
		if !ok {
			return 0, false
		}
		chromaBytes, ok := checkedMul64(cPlane, 2)
		if !ok {
			return 0, false
		}
		blackBytes, ok := checkedMul64(8*int64(h3)*mxx, 8*int64(v3)*myy)
		if !ok {
			return 0, false
		}
		cmykBytes, ok := checkedMul64(pixels, 4)
		if !ok {
			return 0, false
		}
		for _, add := range []int64{paddedY, chromaBytes, blackBytes, cmykBytes} {
			if peak, ok = checkedAdd64(peak, add); !ok {
				return 0, false
			}
		}
	default:
		otherBytes, ok := checkedMul64(paddedY, int64(numComps))
		if !ok {
			return 0, false
		}
		if peak, ok = checkedAdd64(peak, otherBytes); !ok {
			return 0, false
		}
	}

	// 2. Progressive coefficient buffers: image/jpeg allocates
	//    make([]block, mxx*myy*hi*vi) where block is [64]int32 (256 bytes/block).
	if info.Progressive() {
		mxy, ok := checkedMul64(mxx, myy)
		if !ok {
			return 0, false
		}
		const blockBytes = 64 * 4
		for ci := 0; ci < numComps; ci++ {
			hi, vi := int64(1), int64(1)
			if numComps > 1 {
				ch, cv := info.ComponentSampling(ci)
				if ch > 0 {
					hi = int64(ch)
				}
				if cv > 0 {
					vi = int64(cv)
				}
			}
			blocks, ok := checkedMul64(mxy, hi*vi)
			if !ok {
				return 0, false
			}
			compBytes, ok := checkedMul64(blocks, blockBytes)
			if !ok {
				return 0, false
			}
			if peak, ok = checkedAdd64(peak, compBytes); !ok {
				return 0, false
			}
		}
	}

	// 3. Post-decode RasterFromImage + ConvertRaster allocations.
	nativeCh := int64(numComps)
	wantCh := int64(want.Channels())
	if numComps == 3 && info.InputColorSpace() == djpeg.ColorSpaceYCbCr && want == djpeg.PixelFormatGray8 {
		// GrayFromYCbCr allocates 1x directly without RGB24 intermediate.
		if peak, ok = checkedAdd64(peak, pixels); !ok {
			return 0, false
		}
	} else {
		nativeBytes, ok := checkedMul64(pixels, nativeCh)
		if !ok {
			return 0, false
		}
		if peak, ok = checkedAdd64(peak, nativeBytes); !ok {
			return 0, false
		}
		if wantCh > 0 && wantCh != nativeCh {
			wantBytes, ok := checkedMul64(pixels, wantCh)
			if !ok {
				return 0, false
			}
			if peak, ok = checkedAdd64(peak, wantBytes); !ok {
				return 0, false
			}
		}
	}
	return peak, true
}

func (d *stdlibDecoder) DecodeRaster(r io.Reader, opts ...djpeg.Option) (*djpeg.Raster, error) {
	data, o, err := d.resolveAndRead(context.Background(), r, opts)
	if err != nil {
		return nil, err
	}
	return d.decodeRasterFromData(o.Context, data, &o)
}

func (d *stdlibDecoder) DecodeRasterBytes(ctx context.Context, data []byte, opts ...djpeg.Option) (*djpeg.Raster, error) {
	o := portable.ResolveOptions(portable.Merge(d.defaults, opts))
	effectiveCtx, stop := mergeContexts(ctx, o.Context)
	defer stop()
	if err := effectiveCtx.Err(); err != nil {
		return nil, err
	}
	return d.decodeRasterFromData(effectiveCtx, data, &o)
}

func (d *stdlibDecoder) decodeRasterFromData(ctx context.Context, data []byte, o *djpeg.Options) (*djpeg.Raster, error) {
	info, want, err := d.plan(data, o)
	if err != nil {
		return nil, err
	}
	if o.MaxMemoryBytes > 0 {
		est, ok := estimateStdlibPeakBytes(info, want, int64(len(data)))
		if !ok || est > o.MaxMemoryBytes {
			return nil, fmt.Errorf("%w: stdlib decode needs ~%d bytes (input %d), limit is %d", djpeg.ErrMemoryLimit, est, len(data), o.MaxMemoryBytes)
		}
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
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
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	// Defense-in-depth: confirm image/jpeg's decoded color model agrees with
	// what portable.Scan predicted (guards against any post-SOS or stdlib drift).
	if len(info.Components) == 3 {
		_, isRGBA := img.(*image.RGBA)
		_, isYCbCr := img.(*image.YCbCr)
		if info.InputColorSpace() == djpeg.ColorSpaceRGB && !isRGBA {
			return nil, fmt.Errorf("%w: image/jpeg decoded 3-component RGB image as %T", djpeg.ErrUnsupported, img)
		}
		if info.InputColorSpace() == djpeg.ColorSpaceYCbCr && !isYCbCr {
			return nil, fmt.Errorf("%w: image/jpeg decoded 3-component YCbCr image as %T", djpeg.ErrUnsupported, img)
		}
	}
	var raster *djpeg.Raster
	if ycc, ok := img.(*image.YCbCr); ok && want == djpeg.PixelFormatGray8 {
		// Like libjpeg, grayscale output of a YCbCr JPEG is the Y plane.
		raster, err = portable.GrayFromYCbCrContext(ctx, ycc)
		if err != nil {
			return nil, err
		}
		if raster == nil {
			return nil, fmt.Errorf("%w: failed to extract luma plane", djpeg.ErrInvalidJPEG)
		}
	} else {
		raster, err = portable.RasterFromImageContext(ctx, img)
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
		if err := portable.InvertSamplesContext(ctx, raster.Pix); err != nil {
			return nil, err
		}
	}
	return portable.ConvertRasterContext(ctx, raster, want)
}
