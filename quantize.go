package djpeg

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"math"
	"strings"

	"github.com/dh-kam/djpeg-go/internal/domain"
	internaloutput "github.com/dh-kam/djpeg-go/internal/output"
)

// Palette returns the current quantized output palette after Start.
func (d *Decoder) Palette() color.Palette {
	if d == nil {
		return nil
	}
	return append(color.Palette(nil), d.palette...)
}

// NewColormap switches quantized output to a new external colormap and resets
// output scanline state. It mirrors libjpeg's jpeg_new_colormap at the facade
// level for the buffered quantized raster path.
func (d *Decoder) NewColormap(palette color.Palette) error {
	if err := d.ensureEngine(); err != nil {
		return err
	}
	if d.opts.Context != nil {
		if err := d.opts.Context.Err(); err != nil {
			return wrapDecodeError("new colormap", err)
		}
	}
	if !d.started || d.finished || d.quantSource == nil || d.output.PixelFormat != PixelFormatIndexed8 {
		return fmt.Errorf("%w: NewColormap requires started quantized output", ErrInvalidOption)
	}
	if d.opts.BufferedImage && d.outputPass {
		return fmt.Errorf("%w: NewColormap must be called between buffered output passes", ErrInvalidOption)
	}
	next := clonePalette(palette)
	if len(next) == 0 {
		return fmt.Errorf("%w: colormap must not be empty", ErrInvalidOption)
	}
	candidate := d.opts
	candidate.Colormap = next
	candidate.QuantizeColors = true
	if err := d.validateOptionsCandidate(candidate); err != nil {
		return err
	}
	prevOpts := d.opts
	d.opts = candidate
	quantized, err := d.quantizeRaster(d.quantSource)
	if err != nil {
		d.opts = prevOpts
		return err
	}
	d.scaled = quantized
	d.scaledNextRow = 0
	d.palette = append(color.Palette(nil), quantized.Palette...)
	d.output.Quantized = true
	d.output.DesiredNumColors = len(d.palette)
	d.output.ActualNumColors = len(d.palette)
	return nil
}

func (d *Decoder) quantizeRaster(src *Raster) (*Raster, error) {
	if d.opts.Context != nil {
		if err := d.opts.Context.Err(); err != nil {
			return nil, wrapDecodeError("quantize", err)
		}
	}
	if src == nil {
		return nil, fmt.Errorf("%w: missing decoded raster for quantization", ErrInvalidOption)
	}
	outputCS, err := outputColorSpaceForRaster(src.Format)
	if err != nil {
		return nil, err
	}
	dither, err := d.opts.DitherMode.outputDitherMode()
	if err != nil {
		return nil, err
	}
	onePass, err := d.opts.QuantizationMode.onePass()
	if err != nil {
		return nil, err
	}
	colormap, err := outputColormapFromPalette(d.opts.Colormap, src.Format)
	if err != nil {
		return nil, err
	}

	width := src.Rect.Dx()
	height := src.Rect.Dy()
	ch := int64(src.Format.Channels())
	if d.opts.MaxMemoryBytes > 0 && width > 0 && height > 0 {
		w64, h64 := int64(width), int64(height)
		if w64 > math.MaxInt64/h64 {
			return nil, fmt.Errorf("%w: quantized raster dimensions overflow", ErrMemoryLimit)
		}
		pixels := w64 * h64
		// Account for rows headers + QuantizeRows indexed rows/headers + output Raster + FS error buffers.
		est := pixels*2 + h64*48
		effDither := dither
		if effDither == internaloutput.DitherDefault {
			effDither = internaloutput.DitherFS
		}
		if ch == 3 && effDither == internaloutput.DitherOrdered && (colormap != nil || !onePass) {
			effDither = internaloutput.DitherFS
		}
		if effDither == internaloutput.DitherFS {
			est += 2 * (w64 + 2) * ch * 8
		}
		if colormap == nil && !onePass && ch >= 3 {
			// collectRGBHistogram uses 5-6-5 16-bit keys (up to 65,536 bins)
			// holding map[uint16]*rgbBin + *rgbBin + []rgbHistPoint (~128 B/bin).
			bins := pixels
			if bins > 65536 {
				bins = 65536
			}
			est += bins * 128
		}
		if effDither == internaloutput.DitherNone && ch == 3 {
			// quantizeNearest allocates a map[uint32]byte cache up to 65,536 entries.
			cacheEntries := pixels
			if cacheEntries > 65536 {
				cacheEntries = 65536
			}
			est += cacheEntries * 48
		}
		if err := d.checkAdditionalMemory(est, "quantized raster"); err != nil {
			return nil, err
		}
	}
	rows := make([][]byte, height)
	for y := 0; y < height; y++ {
		rows[y] = src.Pix[y*src.Stride : y*src.Stride+width*src.Format.Channels()]
	}
	desired := d.desiredNumColors()
	info := &internaloutput.ImageInfo{
		Width:          width,
		Height:         height,
		NumComponents:  src.Format.Channels(),
		ColorSpace:     outputCS,
		QuantizeColors: true,
		DesiredColors:  desired,
		Colormap:       colormap,
		DataPrecision:  8,
	}
	indexRows, qmap, err := internaloutput.QuantizeRows(rows, info, internaloutput.QuantizeOptions{
		DesiredColors: desired,
		Colormap:      colormap,
		Dither:        dither,
		OnePass:       onePass,
		Context:       d.opts.Context,
	})
	if err != nil {
		return nil, wrapQuantizeError(err)
	}

	out := NewRaster(width, height, PixelFormatIndexed8)
	if out.Format == PixelFormatUnknown {
		return nil, fmt.Errorf("%w: quantized raster dimensions %dx%d overflow", ErrMemoryLimit, width, height)
	}
	for y, row := range indexRows {
		copy(out.Pix[y*out.Stride:y*out.Stride+width], row)
	}
	out.Palette = paletteFromOutputColormap(qmap, src.Format)
	return out, nil
}

func outputColorSpaceForRaster(format PixelFormat) (internaloutput.ColorSpace, error) {
	switch format {
	case PixelFormatGray8:
		return internaloutput.ColorSpaceGrayscale, nil
	case PixelFormatRGB24:
		return internaloutput.ColorSpaceRGB, nil
	case PixelFormatYCbCr24:
		return internaloutput.ColorSpaceYCbCr, nil
	case PixelFormatBigGamutYCbCr24:
		return internaloutput.ColorSpaceBigGamutYCbCr, nil
	case PixelFormatCMYK32:
		return internaloutput.ColorSpaceCMYK, nil
	case PixelFormatYCCK32:
		return internaloutput.ColorSpaceYCCK, nil
	default:
		return internaloutput.ColorSpaceRGB,
			fmt.Errorf("%w: quantized output supports gray, rgb, ycbcr, big-gamut-ycbcr, cmyk, and ycck output, got %s", ErrUnsupported, format)
	}
}

func outputColormapFromPalette(palette color.Palette, format PixelFormat) (*internaloutput.Colormap, error) {
	if palette == nil {
		return nil, nil
	}
	if len(palette) == 0 {
		return nil, fmt.Errorf("%w: colormap must not be empty", ErrInvalidOption)
	}
	if len(palette) > 256 {
		return nil, fmt.Errorf("%w: colormap has %d colors, max is 256", ErrInvalidOption, len(palette))
	}
	switch format {
	case PixelFormatGray8:
		gray := make([]uint8, len(palette))
		for i, c := range palette {
			gray[i] = color.GrayModel.Convert(c).(color.Gray).Y
		}
		return &internaloutput.Colormap{Maps: [][]uint8{gray}, NumColors: len(palette)}, nil
	case PixelFormatRGB24:
		red := make([]uint8, len(palette))
		green := make([]uint8, len(palette))
		blue := make([]uint8, len(palette))
		for i, c := range palette {
			r, g, b, _ := c.RGBA()
			red[i] = byte(r >> 8)
			green[i] = byte(g >> 8)
			blue[i] = byte(b >> 8)
		}
		return &internaloutput.Colormap{Maps: [][]uint8{red, green, blue}, NumColors: len(palette)}, nil
	case PixelFormatYCbCr24:
		luma := make([]uint8, len(palette))
		cbMap := make([]uint8, len(palette))
		crMap := make([]uint8, len(palette))
		for i, c := range palette {
			r, g, b, _ := c.RGBA()
			luma[i], cbMap[i], crMap[i] = color.RGBToYCbCr(byte(r>>8), byte(g>>8), byte(b>>8))
		}
		return &internaloutput.Colormap{Maps: [][]uint8{luma, cbMap, crMap}, NumColors: len(palette)}, nil
	case PixelFormatBigGamutYCbCr24:
		luma := make([]uint8, len(palette))
		cbMap := make([]uint8, len(palette))
		crMap := make([]uint8, len(palette))
		for i, c := range palette {
			r, g, b, _ := c.RGBA()
			luma[i], cbMap[i], crMap[i] = rgbToBigGamutYCbCr(byte(r>>8), byte(g>>8), byte(b>>8))
		}
		return &internaloutput.Colormap{Maps: [][]uint8{luma, cbMap, crMap}, NumColors: len(palette)}, nil
	case PixelFormatCMYK32:
		cyan := make([]uint8, len(palette))
		magenta := make([]uint8, len(palette))
		yellow := make([]uint8, len(palette))
		black := make([]uint8, len(palette))
		for i, c := range palette {
			cmyk := color.CMYKModel.Convert(c).(color.CMYK)
			cyan[i] = cmyk.C
			magenta[i] = cmyk.M
			yellow[i] = cmyk.Y
			black[i] = cmyk.K
		}
		return &internaloutput.Colormap{Maps: [][]uint8{cyan, magenta, yellow, black}, NumColors: len(palette)}, nil
	case PixelFormatYCCK32:
		luma := make([]uint8, len(palette))
		cbMap := make([]uint8, len(palette))
		crMap := make([]uint8, len(palette))
		black := make([]uint8, len(palette))
		for i, c := range palette {
			cmyk := color.CMYKModel.Convert(c).(color.CMYK)
			luma[i], cbMap[i], crMap[i] = color.RGBToYCbCr(255-cmyk.C, 255-cmyk.M, 255-cmyk.Y)
			black[i] = cmyk.K
		}
		return &internaloutput.Colormap{Maps: [][]uint8{luma, cbMap, crMap, black}, NumColors: len(palette)}, nil
	default:
		return nil, fmt.Errorf("%w: quantized output supports gray, rgb, ycbcr, big-gamut-ycbcr, cmyk, and ycck output, got %s", ErrUnsupported, format)
	}
}

func paletteFromOutputColormap(cmap *internaloutput.Colormap, format PixelFormat) color.Palette {
	if cmap == nil || cmap.NumColors <= 0 || len(cmap.Maps) == 0 {
		return nil
	}
	palette := make(color.Palette, cmap.NumColors)
	if len(cmap.Maps) == 1 {
		gray := cmap.Maps[0]
		for i := range palette {
			palette[i] = color.Gray{Y: gray[i]}
		}
		return palette
	}
	if len(cmap.Maps) >= 4 {
		first := cmap.Maps[0]
		second := cmap.Maps[1]
		third := cmap.Maps[2]
		black := cmap.Maps[3]
		for i := range palette {
			c, m, y := first[i], second[i], third[i]
			if format == PixelFormatYCCK32 {
				c, m, y = yccToCMY(first[i], second[i], third[i])
			}
			palette[i] = color.CMYK{C: c, M: m, Y: y, K: black[i]}
		}
		return palette
	}
	red := cmap.Maps[0]
	green := cmap.Maps[1]
	blue := cmap.Maps[2]
	for i := range palette {
		r, g, b := red[i], green[i], blue[i]
		if format == PixelFormatYCbCr24 {
			r, g, b = color.YCbCrToRGB(red[i], green[i], blue[i])
		} else if format == PixelFormatBigGamutYCbCr24 {
			r, g, b = bigGamutYCbCrToRGB(red[i], green[i], blue[i])
		}
		palette[i] = color.RGBA{R: r, G: g, B: b, A: 0xff}
	}
	return palette
}

func wrapQuantizeError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("quantize: %w", err)
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "unsupported") {
		return fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	return fmt.Errorf("%w: %v", ErrInvalidOption, err)
}

func (d *Decoder) validateConfiguredConversion(cfg *Config) error {
	if cfg.PixelFormat == PixelFormatUnknown {
		return fmt.Errorf("%w: unsupported %d-component conversion from %s to %s",
			ErrUnsupported, cfg.InputComponents, cfg.InputColorSpace, cfg.ColorSpace)
	}
	if cfg.InputComponents > 0 && !domain.ConversionSupported(cfg.InputComponents, markerColorSpace(cfg.InputColorSpace), markerColorSpace(cfg.ColorSpace)) {
		return fmt.Errorf("%w: unsupported %d-component conversion from %s to %s",
			ErrUnsupported, cfg.InputComponents, cfg.InputColorSpace, cfg.ColorSpace)
	}
	return nil
}

func (d *Decoder) applyOutputColorSpaceToConfig(cfg *Config) error {
	if d.opts.OutputColorSpace == ColorSpaceUnknown {
		return d.validateConfiguredConversion(cfg)
	}
	if cfg.InputComponents > 0 && !domain.ConversionSupported(cfg.InputComponents, markerColorSpace(cfg.InputColorSpace), markerColorSpace(d.opts.OutputColorSpace)) {
		return fmt.Errorf("%w: unsupported %d-component conversion from %s to %s",
			ErrUnsupported, cfg.InputComponents, cfg.InputColorSpace, d.opts.OutputColorSpace)
	}
	switch d.opts.OutputColorSpace {
	case ColorSpaceGray:
		cfg.PixelFormat = PixelFormatGray8
		cfg.ColorSpace = ColorSpaceGray
	case ColorSpaceRGB:
		cfg.PixelFormat = PixelFormatRGB24
		cfg.ColorSpace = ColorSpaceRGB
	case ColorSpaceYCbCr:
		cfg.PixelFormat = PixelFormatYCbCr24
		cfg.ColorSpace = ColorSpaceYCbCr
	case ColorSpaceCMYK:
		cfg.PixelFormat = PixelFormatCMYK32
		cfg.ColorSpace = ColorSpaceCMYK
	case ColorSpaceYCCK:
		cfg.PixelFormat = PixelFormatYCCK32
		cfg.ColorSpace = ColorSpaceYCCK
	case ColorSpaceBigGamutRGB:
		cfg.PixelFormat = PixelFormatRGB24
		cfg.ColorSpace = ColorSpaceBigGamutRGB
	case ColorSpaceBigGamutYCbCr:
		cfg.PixelFormat = PixelFormatBigGamutYCbCr24
		cfg.ColorSpace = ColorSpaceBigGamutYCbCr
	default:
		return fmt.Errorf("%w: output color space %s is not supported", ErrUnsupported, d.opts.OutputColorSpace)
	}
	cfg.Components = cfg.PixelFormat.Channels()
	cfg.Stride = cfg.Width * cfg.Components
	return nil
}

func (d *Decoder) scaleHandledByDecoder() (bool, error) {
	_, enabled, err := d.opts.scaleSize()
	return enabled, err
}

func (d *Decoder) applyScaleToConfig(cfg *Config) error {
	scale, enabled, err := d.opts.scaleSize()
	if err != nil {
		return err
	}
	if !enabled {
		return nil
	}
	width, height, err := scaledDimensions(cfg.Width, cfg.Height, scale)
	if err != nil {
		return err
	}
	cfg.Width = width
	cfg.Height = height
	cfg.Stride = width * cfg.Components
	return nil
}

func (d *Decoder) applyQuantizationToConfig(cfg *Config) error {
	if !d.quantizationRequested() {
		return nil
	}
	switch cfg.PixelFormat {
	case PixelFormatGray8, PixelFormatRGB24, PixelFormatYCbCr24, PixelFormatBigGamutYCbCr24, PixelFormatCMYK32, PixelFormatYCCK32:
	default:
		return fmt.Errorf("%w: quantized output supports gray, rgb, ycbcr, big-gamut-ycbcr, cmyk, and ycck output, got %s", ErrUnsupported, cfg.PixelFormat)
	}
	if len(d.opts.Colormap) == 0 && d.opts.DesiredNumColors > 0 && d.opts.DesiredNumColors < 8 {
		switch cfg.PixelFormat {
		case PixelFormatRGB24, PixelFormatYCbCr24, PixelFormatBigGamutYCbCr24:
			return fmt.Errorf("%w: cannot quantize 3-component output to fewer than 8 colors", ErrInvalidOption)
		}
	}
	cfg.Components = 1
	cfg.Stride = cfg.Width
	cfg.PixelFormat = PixelFormatIndexed8
	cfg.Quantized = true
	cfg.DesiredNumColors = d.desiredNumColors()
	if len(d.opts.Colormap) > 0 {
		cfg.ActualNumColors = len(d.opts.Colormap)
	}
	return nil
}
