package output

import (
	"encoding/binary"
	"fmt"
	"io"
)

// rleWriter writes Utah Raster Toolkit RLE format.
//
// RLE stores scanlines bottom-to-top, so we buffer all rows and write them
// in reverse order during Finish. The format uses a simple run-length encoding.
//
// RLE file structure:
//
//	Header (magic "RLE\n", then binary fields)
//	Color map (optional)
//	Scanline data (bottom-up, run-length encoded)
//	EOF opcode
type rleWriter struct {
	w       io.Writer
	info    *ImageInfo
	rows    [][]byte // buffered rows (top-down)
	rowIdx  int
	indexed bool
	ncolors int
	err     error
}

const (
	rleMagic   = "rle\x95" // RLE magic number (0x95 = 149 decimal version)
	rleOpSkip  = 1         // skip lines
	rleOpColor = 2         // set color channel
	rleOpDump  = 3         // dump pixels
	rleOpRun   = 4         // run of same pixel
	rleOpEOF   = 5         // end of file
	rleNop     = 6         // no-op
	rleComment = 7         // comment
	rleBgColor = 8         // background color (optional)
)

func (r *rleWriter) write(p []byte) {
	if r.err != nil {
		return
	}
	if _, err := r.w.Write(p); err != nil {
		r.err = fmt.Errorf("rle: writing output: %w", err)
	}
}

func (r *rleWriter) writeLE16(v uint16) {
	var buf [2]byte
	binary.LittleEndian.PutUint16(buf[:], v)
	r.write(buf[:])
}

func (r *rleWriter) writeBE16(v uint16) {
	var buf [2]byte
	binary.BigEndian.PutUint16(buf[:], v)
	r.write(buf[:])
}

func (r *rleWriter) writeOpcode(opcode, count int) {
	var buf [2]byte
	buf[0] = byte(opcode)
	buf[1] = byte(count)
	r.write(buf[:])
}

// Start initializes the RLE writer and validates the image can be stored.
func (r *rleWriter) Start(w io.Writer, info *ImageInfo) error {
	if err := validateWriterStart(w, info, "rle"); err != nil {
		return err
	}
	if info.Width > 32767 || info.Height > 32767 {
		return fmt.Errorf("rle: image too large for RLE format (%dx%d)", info.Width, info.Height)
	}
	if info.ColorSpace != ColorSpaceGrayscale && !colorSpaceCanWriteRGB(info.ColorSpace) {
		return fmt.Errorf("rle: unsupported color space")
	}
	r.w = w
	r.info = info
	r.err = nil

	r.ncolors = info.NumComponents
	if colorSpaceCanWriteRGB(info.ColorSpace) {
		r.ncolors = 3
	}
	if r.ncolors != 1 && r.ncolors != 3 {
		return fmt.Errorf("rle: unsupported number of components (%d)", info.NumComponents)
	}

	rowBytes := info.Width * r.ncolors
	r.indexed = info.QuantizeColors && info.Colormap != nil
	if info.QuantizeColors {
		if err := validateColormapForSpace(info.Colormap, info.ColorSpace, "rle"); err != nil {
			return err
		}
		r.indexed = true
	}
	if r.indexed {
		rowBytes = info.Width
	}
	r.rows = make([][]byte, info.Height)
	for i := range r.rows {
		r.rows[i] = make([]byte, rowBytes)
	}
	r.rowIdx = 0
	return nil
}

// WriteScanline buffers one row of pixel data.
func (r *rleWriter) WriteScanline(line []byte) error {
	if r.info == nil {
		return fmt.Errorf("rle: writer not started")
	}
	if r.rowIdx >= r.info.Height {
		return fmt.Errorf("rle: too many scanlines")
	}
	need := expectedInputRowBytes(r.info)
	if len(line) < need {
		return fmt.Errorf("rle: scanline has %d bytes, want at least %d", len(line), need)
	}
	if !r.indexed && colorSpaceCanWriteRGB(r.info.ColorSpace) {
		line = rgbScanline(line, r.info.Width, r.info.ColorSpace, r.info.InvertedCMYK)
	}
	copy(r.rows[r.rowIdx], line)
	r.rowIdx++
	return nil
}

// Finish writes the complete RLE file in bottom-up order with run-length encoding.
func (r *rleWriter) Finish() error {
	if r.info == nil {
		return fmt.Errorf("rle: writer not started")
	}
	ncolors := r.ncolors
	ncmap := 0
	var cmapData []uint16

	// If we have a colormap from quantization, encode it
	if r.info.QuantizeColors && r.info.Colormap != nil {
		ncolors = 1
		cm := r.info.Colormap
		if colorSpaceCanWriteRGB(r.info.ColorSpace) {
			cm = rgbColormap(cm, r.info.ColorSpace, r.info.InvertedCMYK)
		}
		ncmap = len(cm.Maps)
		cmapLen := 256
		cmapData = make([]uint16, ncmap*cmapLen)
		for ci := 0; ci < ncmap; ci++ {
			for i := 0; i < cmapLen; i++ {
				var v byte
				if i < cm.NumColors && i < len(cm.Maps[ci]) {
					v = cm.Maps[ci][i]
				}
				cmapData[ci*cmapLen+i] = uint16(v) << 8 // RLE stores 16-bit color values
			}
		}
	}

	// Write RLE header
	r.write([]byte(rleMagic))
	r.writeLE16(0) // ncolors of background (0 = no background)

	// Color map descriptor
	cmaplen := 0
	if ncmap > 0 {
		cmaplen = 8 // log2(256) = 8
	}
	r.writeLE16(uint16(ncmap))
	r.write([]byte{byte(cmaplen)})

	// Write colormap if present
	if ncmap > 0 && cmapData != nil {
		for _, v := range cmapData {
			r.writeBE16(v)
		}
	}

	// Image dimensions
	r.writeLE16(uint16(0))                 // xmin
	r.writeLE16(uint16(r.info.Width - 1))  // xmax
	r.writeLE16(uint16(0))                 // ymin
	r.writeLE16(uint16(r.info.Height - 1)) // ymax

	// Number of color channels and flags
	r.write([]byte{byte(ncolors)}) // ncolors

	// Pixel data: write rows bottom-up, run-length encoded
	var chData []byte
	if !r.indexed && ncolors > 1 {
		chData = make([]byte, r.info.Width)
	}
	for row := r.info.Height - 1; row >= 0 && r.err == nil; row-- {
		data := r.rows[row]

		// Set color channel 0
		r.writeOpcode(rleOpColor, 0)

		// Encode the row using run-length encoding
		if r.indexed || ncolors == 1 {
			r.encodeRow(data, r.info.Width)
		} else {
			for ch := 0; ch < ncolors && r.err == nil; ch++ {
				r.writeOpcode(rleOpColor, ch)
				for i := 0; i < r.info.Width; i++ {
					chData[i] = data[i*ncolors+ch]
				}
				r.encodeRow(chData, r.info.Width)
			}
		}

		// Skip to next line (advance to next scanline)
		r.writeOpcode(rleOpSkip, 1)
	}

	// EOF opcode
	r.writeOpcode(rleOpEOF, 0)

	if r.err != nil {
		return r.err
	}
	if flusher, ok := r.w.(interface{ Flush() error }); ok {
		return flusher.Flush()
	}
	return nil
}

// encodeRow writes one row of single-channel pixel data using RLE encoding.
func (r *rleWriter) encodeRow(data []byte, width int) {
	col := 0
	for col < width && r.err == nil {
		// Look for a run of identical bytes
		runLen := 1
		for col+runLen < width && data[col+runLen] == data[col] && runLen < 255 {
			runLen++
		}

		if runLen >= 4 {
			r.writeOpcode(rleOpRun, runLen)
			r.write([]byte{data[col]})
			col += runLen
		} else {
			dumpLen := runLen
			for col+dumpLen < width && dumpLen < 255 {
				nextRun := 1
				for col+dumpLen+nextRun < width && data[col+dumpLen+nextRun] == data[col+dumpLen] && nextRun < 4 {
					nextRun++
				}
				if nextRun >= 4 {
					break
				}
				dumpLen++
			}
			r.writeOpcode(rleOpDump, dumpLen)
			r.write(data[col : col+dumpLen])
			col += dumpLen
		}
	}
}
