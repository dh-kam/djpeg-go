package output

import (
	"fmt"
	"io"
	"strconv"
)

// ppmWriter writes PPM (color, P6) or PGM (grayscale, P5) binary format.
type ppmWriter struct {
	w        io.Writer
	info     *ImageInfo
	rowIdx   int
	rowBytes int
	demapBuf []byte
}

// Start writes the PPM/PGM header.
func (p *ppmWriter) Start(w io.Writer, info *ImageInfo) error {
	p.w = nil
	p.info = nil
	p.rowIdx = 0
	p.rowBytes = 0
	if err := validateWriterStart(w, info, "ppm"); err != nil {
		return err
	}
	if info.QuantizeColors {
		if err := validateColormapForSpace(info.Colormap, info.ColorSpace, "ppm"); err != nil {
			return err
		}
	}
	need, err := expectedInputRowBytes(info)
	if err != nil {
		return fmt.Errorf("ppm: %w", err)
	}
	maxInt := int(^uint(0) >> 1)
	if info.ColorSpace != ColorSpaceGrayscale && info.Width > maxInt/3 {
		return fmt.Errorf("ppm: row width %d overflows buffer size", info.Width)
	}

	var hdrBuf [48]byte
	hdr := hdrBuf[:0]
	switch info.ColorSpace {
	case ColorSpaceGrayscale:
		hdr = append(hdr, "P5\n"...)
	case ColorSpaceRGB, ColorSpaceYCbCr, ColorSpaceBigGamutYCbCr, ColorSpaceCMYK, ColorSpaceYCCK:
		hdr = append(hdr, "P6\n"...)
	default:
		return fmt.Errorf("ppm: unsupported color space %d", info.ColorSpace)
	}
	hdr = strconv.AppendInt(hdr, int64(info.Width), 10)
	hdr = append(hdr, ' ')
	hdr = strconv.AppendInt(hdr, int64(info.Height), 10)
	hdr = append(hdr, "\n255\n"...)
	if _, err := w.Write(hdr); err != nil {
		return fmt.Errorf("ppm: writing header: %w", err)
	}
	p.w = w
	p.info = info
	p.rowBytes = need
	return nil
}

// WriteScanline writes one row of raw pixel data.
// For grayscale, line has Width bytes.
// For RGB, line has Width*3 bytes in R,G,B order.
// If quantization is active with a colormap, the line contains colormap
// indices; we demap them to actual pixel values before writing.
func (p *ppmWriter) WriteScanline(line []byte) error {
	if p.info == nil {
		return fmt.Errorf("ppm: writer not started")
	}
	if p.rowIdx >= p.info.Height {
		return fmt.Errorf("ppm: too many scanlines")
	}
	if len(line) < p.rowBytes {
		return fmt.Errorf("ppm: scanline has %d bytes, want at least %d", len(line), p.rowBytes)
	}
	var out []byte

	if p.info.QuantizeColors && p.info.Colormap != nil {
		out = p.demap(line[:p.info.Width])
	} else if p.info.ColorSpace == ColorSpaceGrayscale {
		out = line[:p.info.Width]
	} else {
		out = rgbScanline(line, p.info.Width, p.info.ColorSpace, p.info.InvertedCMYK)
	}

	if _, err := p.w.Write(out); err != nil {
		return fmt.Errorf("ppm: writing scanline: %w", err)
	}
	p.rowIdx++
	return nil
}

// demap converts colormap index values to actual pixel values.
func (p *ppmWriter) demap(line []byte) []byte {
	cm := p.info.Colormap
	maxIdx := cm.NumColors - 1
	switch p.info.ColorSpace {
	case ColorSpaceGrayscale:
		if cap(p.demapBuf) < len(line) {
			p.demapBuf = make([]byte, len(line))
		}
		out := p.demapBuf[:len(line)]
		map0 := cm.Maps[0]
		for i, rawIdx := range line {
			idx := int(rawIdx)
			if idx > maxIdx {
				idx = maxIdx
			}
			out[i] = map0[idx]
		}
		return out
	case ColorSpaceRGB:
		need := len(line) * 3
		if cap(p.demapBuf) < need {
			p.demapBuf = make([]byte, need)
		}
		out := p.demapBuf[:need]
		map0 := cm.Maps[0]
		map1 := cm.Maps[1]
		map2 := cm.Maps[2]
		for i, rawIdx := range line {
			idx := int(rawIdx)
			if idx > maxIdx {
				idx = maxIdx
			}
			out[i*3+0] = map0[idx]
			out[i*3+1] = map1[idx]
			out[i*3+2] = map2[idx]
		}
		return out
	case ColorSpaceYCbCr, ColorSpaceBigGamutYCbCr, ColorSpaceCMYK, ColorSpaceYCCK:
		need := len(line) * 3
		if cap(p.demapBuf) < need {
			p.demapBuf = make([]byte, need)
		}
		out := p.demapBuf[:need]
		for i, rawIdx := range line {
			out[i*3+0], out[i*3+1], out[i*3+2] = colormapEntryToRGB(cm, rawIdx, p.info.ColorSpace, p.info.InvertedCMYK)
		}
		return out
	default:
		return line
	}
}

// Finish flushes the output. For PPM/PGM there is no trailer.
func (p *ppmWriter) Finish() error {
	if p.info == nil {
		return fmt.Errorf("ppm: writer not started")
	}
	if flusher, ok := p.w.(interface{ Flush() error }); ok {
		return flusher.Flush()
	}
	return nil
}
