package djpeg

import (
	"bytes"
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
	options := optionsFromPointer(opts)
	if options.RawDataOut {
		return nil, fmt.Errorf("%w: raw data output requires DecodeRawComponents or Decoder.ReadRawData", ErrInvalidOption)
	}
	var err error
	r, err = oneShotDecodeReader(r)
	if err != nil {
		return nil, err
	}
	dec := newDecoderWithOptions(r, options)
	if _, err := dec.ReadHeader(); err != nil {
		return nil, err
	}
	if err := dec.Start(); err != nil {
		return nil, err
	}

	cfg := dec.OutputConfig()
	raster := NewRaster(cfg.Width, cfg.Height, cfg.PixelFormat)
	if cfg.PixelFormat == PixelFormatIndexed8 {
		raster.Palette = dec.Palette()
	}
	if raster.Format == PixelFormatUnknown {
		return nil, fmt.Errorf("%w: unsupported output pixel format %s", ErrUnsupported, cfg.PixelFormat)
	}

	if options.BufferedImage {
		if ok, err := dec.StartOutput(dec.InputScanNumber()); err != nil {
			return nil, err
		} else if !ok {
			return nil, fmt.Errorf("%w: buffered image output suspended", ErrInvalidOption)
		}
	}
	for y := 0; y < cfg.Height; y++ {
		row := raster.Pix[y*raster.Stride : y*raster.Stride+raster.Stride]
		n, err := dec.ReadScanlines([][]byte{row})
		if err != nil {
			return nil, err
		}
		if n == 0 {
			break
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

func oneShotDecodeReader(r io.Reader) (io.Reader, error) {
	if _, ok := r.(io.ReadSeeker); ok {
		return r, nil
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("%w: read JPEG input: %v", ErrInvalidJPEG, err)
	}
	return bytes.NewReader(data), nil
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
	options := optionsFromPointer(opts)
	options.RawDataOut = true
	var err error
	r, err = oneShotDecodeReader(r)
	if err != nil {
		return nil, Config{}, err
	}
	dec := newDecoderWithOptions(r, options)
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
	dec := newDecoderWithOptions(r, optionsFromPointer(opts))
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
	dec := newDecoderWithOptions(r, optionsFromPointer(opts))
	return dec.ReadHeader()
}
