package djpeg

import (
	"fmt"
	"image"
	"io"
)

// Decode decodes a JPEG into an image.Image.
func Decode(r io.Reader, opts ...Option) (image.Image, error) {
	options := collectOptions(opts)
	return DecodeWithOptions(r, &options)
}

// DecodeWithOptions decodes a JPEG into an image.Image using an Options value.
func DecodeWithOptions(r io.Reader, opts *Options) (image.Image, error) {
	raster, err := DecodeRasterWithOptions(r, opts)
	if err != nil {
		return nil, err
	}
	return raster, nil
}

// DecodeConfig reads JPEG metadata and returns the standard image.Config.
func DecodeConfig(r io.Reader, opts ...Option) (image.Config, error) {
	options := collectOptions(opts)
	cfg, err := DecodeRasterConfigWithOptions(r, &options)
	if err != nil {
		return image.Config{}, err
	}
	return cfg.ImageConfig(), nil
}

// DecodeRaster decodes a JPEG into a raw Gray8 or RGB24 raster.
func DecodeRaster(r io.Reader, opts ...Option) (*Raster, error) {
	options := collectOptions(opts)
	return DecodeRasterWithOptions(r, &options)
}

// DecodeRasterWithOptions decodes a JPEG into a raw raster using an Options
// value.
func DecodeRasterWithOptions(r io.Reader, opts *Options) (*Raster, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: source reader must not be nil", ErrInvalidOption)
	}
	options := optionsFromPointer(opts)
	if options.RawDataOut {
		return nil, fmt.Errorf("%w: raw data output requires DecodeRawComponents or Decoder.ReadRawData", ErrInvalidOption)
	}
	dec := newDecoderWithOptions(r, options)
	defer dec.Abort()
	if _, err := dec.ReadHeader(); err != nil {
		return nil, err
	}
	if err := dec.Start(); err != nil {
		return nil, err
	}

	cfg := dec.OutputConfig()
	if cfg.PixelFormat == PixelFormatUnknown {
		return nil, fmt.Errorf("%w: unsupported output pixel format %s", ErrUnsupported, cfg.PixelFormat)
	}

	// Reuse the facade-owned buffered raster directly when available to avoid
	// allocating a duplicate full-image copy under MaxMemoryBytes.
	if dec.scaled != nil && !dec.cropActive {
		if options.BufferedImage {
			if ok, err := dec.StartOutput(dec.InputScanNumber()); err != nil {
				return nil, err
			} else if !ok {
				return nil, fmt.Errorf("%w: buffered image output suspended", ErrInvalidOption)
			}
		}
		if options.Context != nil || options.ProgressMonitor != nil {
			for y := 0; y < cfg.Height; y++ {
				if options.Context != nil {
					if err := options.Context.Err(); err != nil {
						return nil, wrapDecodeError("read scanlines", err)
					}
				}
				dec.reportProgress(y, cfg.Height)
			}
		}
		raster := dec.scaled
		if cfg.PixelFormat == PixelFormatIndexed8 {
			raster.Palette = dec.Palette()
		}
		dec.scaledNextRow = cfg.Height
		if options.BufferedImage {
			if ok, err := dec.FinishOutput(); err != nil {
				return nil, err
			} else if !ok {
				return nil, fmt.Errorf("%w: buffered image output suspended", ErrInvalidOption)
			}
		}
		if err := dec.Finish(); err != nil {
			return nil, err
		}
		return raster, nil
	}

	if err := dec.checkAdditionalRasterMemory(cfg.Width, cfg.Height, cfg.PixelFormat, "output raster"); err != nil {
		return nil, err
	}
	raster := NewRaster(cfg.Width, cfg.Height, cfg.PixelFormat)
	if raster.Format == PixelFormatUnknown {
		return nil, fmt.Errorf("%w: output raster dimensions %dx%d overflow", ErrMemoryLimit, cfg.Width, cfg.Height)
	}
	if cfg.PixelFormat == PixelFormatIndexed8 {
		raster.Palette = dec.Palette()
	}

	if options.BufferedImage {
		if ok, err := dec.StartOutput(dec.InputScanNumber()); err != nil {
			return nil, err
		} else if !ok {
			return nil, fmt.Errorf("%w: buffered image output suspended", ErrInvalidOption)
		}
	}
	if options.ProgressMonitor != nil {
		var rowSlice [1][]byte
		for y := 0; y < cfg.Height; y++ {
			off := y * raster.Stride
			rowSlice[0] = raster.Pix[off : off+raster.Stride]
			n, err := dec.ReadScanlines(rowSlice[:])
			if err != nil {
				return nil, err
			}
			if n == 0 {
				break
			}
		}
	} else {
		var rowBatch [32][]byte
		for y := 0; y < cfg.Height; {
			step := cfg.Height - y
			if step > len(rowBatch) {
				step = len(rowBatch)
			}
			for i := 0; i < step; i++ {
				off := (y + i) * raster.Stride
				rowBatch[i] = raster.Pix[off : off+raster.Stride]
			}
			n, err := dec.ReadScanlines(rowBatch[:step])
			if err != nil {
				return nil, err
			}
			if n == 0 {
				break
			}
			y += n
		}
	}
	if options.BufferedImage {
		if ok, err := dec.FinishOutput(); err != nil {
			return nil, err
		} else if !ok {
			return nil, fmt.Errorf("%w: buffered image output suspended", ErrInvalidOption)
		}
	}
	if err := dec.Finish(); err != nil {
		return nil, err
	}
	return raster, nil
}

// DecodeRawComponents decodes JPEG samples into downsampled component planes
// using libjpeg-style raw_data_out mode.
func DecodeRawComponents(r io.Reader, opts ...Option) ([]RawComponent, Config, error) {
	options := collectOptions(opts)
	options.RawDataOut = true
	return DecodeRawComponentsWithOptions(r, &options)
}

// DecodeRawComponentsWithOptions decodes JPEG samples into downsampled
// component planes using an Options value.
func DecodeRawComponentsWithOptions(r io.Reader, opts *Options) ([]RawComponent, Config, error) {
	if r == nil {
		return nil, Config{}, fmt.Errorf("%w: source reader must not be nil", ErrInvalidOption)
	}
	options := optionsFromPointer(opts)
	options.RawDataOut = true
	dec := newDecoderWithOptions(r, options)
	defer dec.Abort()
	if _, err := dec.ReadHeader(); err != nil {
		return nil, Config{}, err
	}
	if err := dec.StartDecompress(); err != nil {
		return nil, Config{}, err
	}
	if options.BufferedImage {
		if ok, err := dec.StartOutput(dec.InputScanNumber()); err != nil {
			return nil, Config{}, err
		} else if !ok {
			return nil, Config{}, fmt.Errorf("%w: buffered raw output suspended", ErrInvalidOption)
		}
	}
	components, err := dec.ReadRawData()
	if err != nil {
		return nil, Config{}, err
	}
	cfg := dec.OutputConfig()
	if options.BufferedImage {
		if ok, err := dec.FinishOutput(); err != nil {
			return nil, Config{}, err
		} else if !ok {
			return nil, Config{}, fmt.Errorf("%w: buffered raw output suspended", ErrInvalidOption)
		}
	}
	if err := dec.FinishDecompress(); err != nil {
		return nil, Config{}, err
	}
	return components, cfg, nil
}

// DecodeCoefficients decodes JPEG entropy data into quantized DCT coefficient
// blocks using a libjpeg-style jpeg_read_coefficients path.
func DecodeCoefficients(r io.Reader, opts ...Option) ([]CoefficientComponent, Config, error) {
	options := collectOptions(opts)
	return DecodeCoefficientsWithOptions(r, &options)
}

// DecodeCoefficientsWithOptions decodes JPEG entropy data into quantized DCT
// coefficient blocks using an Options value.
func DecodeCoefficientsWithOptions(r io.Reader, opts *Options) ([]CoefficientComponent, Config, error) {
	if r == nil {
		return nil, Config{}, fmt.Errorf("%w: source reader must not be nil", ErrInvalidOption)
	}
	dec := newDecoderWithOptions(r, optionsFromPointer(opts))
	defer dec.Abort()
	cfg, err := dec.ReadHeader()
	if err != nil {
		return nil, Config{}, err
	}
	components, err := dec.ReadCoefficients()
	if err != nil {
		return nil, Config{}, err
	}
	return components, cfg, nil
}

// DecodeRasterConfig reads JPEG metadata and returns raster metadata.
func DecodeRasterConfig(r io.Reader, opts ...Option) (Config, error) {
	options := collectOptions(opts)
	return DecodeRasterConfigWithOptions(r, &options)
}

// DecodeRasterConfigWithOptions reads JPEG metadata using an Options value.
func DecodeRasterConfigWithOptions(r io.Reader, opts *Options) (Config, error) {
	if r == nil {
		return Config{}, fmt.Errorf("%w: source reader must not be nil", ErrInvalidOption)
	}
	dec := newDecoderWithOptions(r, optionsFromPointer(opts))
	defer dec.Abort()
	return dec.ReadHeader()
}
