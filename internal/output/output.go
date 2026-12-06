// Package output implements image format writers for the djpeg decompressor.
//
// It provides a Writer interface and factory functions for producing output in
// PPM/PGM, BMP, GIF, Targa, and RLE formats. Each writer implements the
// Start/WriteScanline/Finish lifecycle pattern.
package output

import (
	"fmt"
	"io"
	"sync"
)

// ColorSpace represents the color space of the output image.
type ColorSpace int

const (
	ColorSpaceGrayscale ColorSpace = iota
	ColorSpaceRGB
	ColorSpaceYCbCr
	ColorSpaceBigGamutYCbCr
	ColorSpaceCMYK
	ColorSpaceYCCK
)

// Colormap holds an optional palette for indexed-color output.
// Each entry in Maps is a slice of N uint8 values, one per channel.
// Maps has length 1 for grayscale, 3 for RGB/YCbCr, or 4 for CMYK/YCCK.
type Colormap struct {
	Maps      [][]uint8
	NumColors int
	// RGBSource indicates that Maps contains 3-channel RGB entries (for example
	// loaded via ReadColorMap from a GIF/PPM file) that should be converted when
	// quantizing non-RGB color spaces such as YCbCr or CMYK.
	RGBSource bool
}

// ImageInfo carries the metadata needed by output writers, mirroring
// the fields that the C code reads from j_decompress_ptr.
type ImageInfo struct {
	Width          int
	Height         int
	NumComponents  int // 1 for grayscale, 3 for RGB, 4 for CMYK
	ColorSpace     ColorSpace
	InvertedCMYK   bool      // true for Adobe APP14 CMYK/YCCK (255 = no ink)
	QuantizeColors bool      // whether color quantization is active
	DesiredColors  int       // desired number of colors (0 = unlimited)
	Colormap       *Colormap // colormap if QuantizeColors is true
	XDensity       int       // pixels per unit (used by BMP)
	YDensity       int
	DensityUnit    int // 1=dpi, 2=dpcm
	DataPrecision  int // bits per sample (8 or 12)
}

// Writer is the interface that all output format writers must implement.
// Callers invoke Start once, WriteScanline for each row (top to bottom),
// and Finish when all rows have been written.
type Writer interface {
	// Start writes any file header and prepares the writer to receive rows.
	// info describes the image dimensions and color space.
	Start(w io.Writer, info *ImageInfo) error

	// WriteScanline writes one row of pixel data.
	// For RGB images, line contains width*3 bytes in R,G,B order.
	// For grayscale images, line contains width bytes.
	// The caller owns the slice; the writer must not retain it.
	WriteScanline(line []byte) error

	// Finish writes any trailer, flushes, and completes the output.
	Finish() error
}

// Format identifies an output image format.
type Format string

const (
	FormatPPM    Format = "ppm"
	FormatBMP    Format = "bmp"
	FormatBMPOS2 Format = "os2"
	FormatGIF    Format = "gif"
	FormatGIF0   Format = "gif0"
	FormatTarga  Format = "targa"
	FormatRLE    Format = "rle"
)

var (
	registryMu sync.RWMutex
	registry   = map[Format]func() Writer{
		FormatPPM:    func() Writer { return &ppmWriter{} },
		FormatBMP:    func() Writer { return &bmpWriter{} },
		FormatBMPOS2: func() Writer { return &bmpWriter{os2: true} },
		FormatGIF:    func() Writer { return &gifWriter{} },
		FormatGIF0:   func() Writer { return &gifWriter{uncompressed: true} },
		FormatTarga:  func() Writer { return &targaWriter{} },
		FormatRLE:    func() Writer { return &rleWriter{} },
	}
)

// Register makes a Writer implementation available under format f, so new
// output formats are added without touching NewWriter. It replaces any
// previous registration of f. Passing a nil constructor unregisters f.
func Register(f Format, newWriter func() Writer) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if newWriter == nil {
		delete(registry, f)
		return
	}
	registry[f] = newWriter
}

// NewWriter creates a Writer for the requested output format.
func NewWriter(f Format) (Writer, error) {
	registryMu.RLock()
	newWriter, ok := registry[f]
	registryMu.RUnlock()
	if !ok || newWriter == nil {
		return nil, fmt.Errorf("unsupported output format: %s", f)
	}
	return newWriter(), nil
}
