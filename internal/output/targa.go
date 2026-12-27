package output

import (
	"fmt"
	"io"
)

// targaWriter writes Targa/TGA image format.
//
// Supports uncompressed grayscale (8-bit) and uncompressed true-color
// (24-bit BGR) images. Top-down, non-interlaced. When color quantization
// is active with a palette, the writer emits a colormapped TGA image.
type targaWriter struct {
	w           io.Writer
	info        *ImageInfo
	useColormap bool
	buf         []byte // reusable row buffer for BGR, grayscale demap, or clamped indices
	rowIdx      int
}

// Start writes the TGA file header.
func (t *targaWriter) Start(w io.Writer, info *ImageInfo) error {
	t.w = nil
	t.info = nil
	t.useColormap = false
	t.buf = nil
	t.rowIdx = 0
	if err := validateWriterStart(w, info, "targa"); err != nil {
		return err
	}
	if info.Width > 65535 || info.Height > 65535 {
		return fmt.Errorf("targa: image dimensions %dx%d exceed 65535", info.Width, info.Height)
	}

	// Determine image type and bits per pixel
	var imageType byte
	var bitsPerPixel byte
	var numColors int
	var useColormap bool
	var buf []byte

	switch info.ColorSpace {
	case ColorSpaceGrayscale:
		if info.QuantizeColors {
			if err := validateColormapForSpace(info.Colormap, info.ColorSpace, "targa"); err != nil {
				return err
			}
			buf = make([]byte, info.Width)
		}
		// Targa doesn't have a mapped grayscale format; demap if quantized.
		imageType = 3 // uncompressed grayscale
		bitsPerPixel = 8

	case ColorSpaceRGB, ColorSpaceYCbCr, ColorSpaceBigGamutYCbCr, ColorSpaceCMYK, ColorSpaceYCCK:
		if info.QuantizeColors {
			if err := validateColormapForSpace(info.Colormap, info.ColorSpace, "targa"); err != nil {
				return err
			}
			numColors = info.Colormap.NumColors
			imageType = 1 // colormapped
			bitsPerPixel = 8
			useColormap = true
			buf = make([]byte, info.Width)
		} else {
			imageType = 2 // uncompressed true-color
			bitsPerPixel = 24
			buf = make([]byte, info.Width*3)
		}

	default:
		return fmt.Errorf("targa: unsupported color space")
	}
	if _, err := expectedInputRowBytes(info); err != nil {
		return fmt.Errorf("targa: %w", err)
	}

	// Build the 18-byte TGA header
	var header [18]byte

	if useColormap {
		header[1] = 1 // color map type 1 (has colormap)
		header[5] = byte(numColors & 0xFF)
		header[6] = byte(numColors >> 8)
		header[7] = 24 // bits per color map entry
	}

	header[2] = imageType
	header[12] = byte(info.Width & 0xFF)
	header[13] = byte(info.Width >> 8)
	header[14] = byte(info.Height & 0xFF)
	header[15] = byte(info.Height >> 8)
	header[16] = bitsPerPixel
	header[17] = 0x20 // top-down, non-interlaced

	if _, err := w.Write(header[:]); err != nil {
		return fmt.Errorf("targa: writing header: %w", err)
	}

	// Write the colormap if present (BGR order)
	if useColormap && info.Colormap != nil {
		cm := rgbColormap(info.Colormap, info.ColorSpace, info.InvertedCMYK)
		for i := 0; i < numColors; i++ {
			// TGA colormap is BGR
			b := cm.Maps[2][i]
			gv := cm.Maps[1][i]
			r := cm.Maps[0][i]
			if _, err := w.Write([]byte{b, gv, r}); err != nil {
				return fmt.Errorf("targa: writing colormap: %w", err)
			}
		}
	}

	t.w = w
	t.info = info
	t.useColormap = useColormap
	t.buf = buf
	return nil
}

// WriteScanline writes one row of pixel data.
// For full-color RGB, pixels are converted from RGB to BGR order.
// For colormapped or grayscale, data is written as-is (after optional demapping).
func (t *targaWriter) WriteScanline(line []byte) error {
	if t.info == nil {
		return fmt.Errorf("targa: writer not started")
	}
	if t.rowIdx >= t.info.Height {
		return fmt.Errorf("targa: too many scanlines")
	}
	need, err := expectedInputRowBytes(t.info)
	if err != nil {
		return fmt.Errorf("targa: %w", err)
	}
	if len(line) < need {
		return fmt.Errorf("targa: scanline has %d bytes, want at least %d", len(line), need)
	}
	var out []byte

	switch t.info.ColorSpace {
	case ColorSpaceGrayscale:
		if t.info.QuantizeColors && t.info.Colormap != nil {
			map0 := t.info.Colormap.Maps[0]
			maxIdx := t.info.Colormap.NumColors - 1
			for i := 0; i < t.info.Width; i++ {
				idx := int(line[i])
				if idx > maxIdx {
					idx = maxIdx
				}
				t.buf[i] = map0[idx]
			}
			out = t.buf
		} else {
			out = line[:t.info.Width]
		}

	case ColorSpaceRGB, ColorSpaceYCbCr, ColorSpaceBigGamutYCbCr, ColorSpaceCMYK, ColorSpaceYCCK:
		if t.useColormap {
			maxIdx := byte(t.info.Colormap.NumColors - 1)
			for i := 0; i < t.info.Width; i++ {
				idx := line[i]
				if idx > maxIdx {
					idx = maxIdx
				}
				t.buf[i] = idx
			}
			out = t.buf
		} else {
			rgb := rgbScanline(line, t.info.Width, t.info.ColorSpace, t.info.InvertedCMYK)
			for i := 0; i < t.info.Width; i++ {
				t.buf[i*3+0] = rgb[i*3+2] // B
				t.buf[i*3+1] = rgb[i*3+1] // G
				t.buf[i*3+2] = rgb[i*3+0] // R
			}
			out = t.buf
		}
	}

	if _, err := t.w.Write(out); err != nil {
		return fmt.Errorf("targa: writing scanline: %w", err)
	}
	t.rowIdx++
	return nil
}

// Finish flushes the output. TGA has no trailer.
func (t *targaWriter) Finish() error {
	if t.info == nil {
		return fmt.Errorf("targa: writer not started")
	}
	if flusher, ok := t.w.(interface{ Flush() error }); ok {
		return flusher.Flush()
	}
	return nil
}
