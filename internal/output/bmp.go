package output

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
)

// bmpWriter writes Windows BMP (or OS/2 1.x BMP) format.
//
// The implementation stores all scanlines in memory so it can write them
// in bottom-up order as required by the BMP specification. Rows are padded
// to 4-byte boundaries. Grayscale and quantized output use an 8-bit palette.
type bmpWriter struct {
	w        io.Writer
	info     *ImageInfo
	os2      bool
	indexed  bool
	rows     [][]byte // buffered pixel rows (top-down order)
	rowIdx   int      // next row to fill
	rowWidth int      // bytes per row including padding
}

// Start initializes the writer. The actual BMP header is deferred until
// Finish because we need the complete image data to compute file size.
func (b *bmpWriter) Start(w io.Writer, info *ImageInfo) error {
	b.w = nil
	b.info = nil
	b.rows = nil
	b.rowIdx = 0
	b.rowWidth = 0
	if err := validateWriterStart(w, info, "bmp"); err != nil {
		return err
	}
	if b.os2 {
		if info.Width > 65535 || info.Height > 65535 {
			return fmt.Errorf("bmp: OS/2 BMP dimensions %dx%d exceed 65535", info.Width, info.Height)
		}
	} else if info.Width > math.MaxInt32 || info.Height > math.MaxInt32 {
		return fmt.Errorf("bmp: BMP dimensions %dx%d exceed signed 32-bit limit", info.Width, info.Height)
	}

	var indexed bool
	switch info.ColorSpace {
	case ColorSpaceGrayscale:
		indexed = true
	case ColorSpaceRGB, ColorSpaceYCbCr, ColorSpaceBigGamutYCbCr, ColorSpaceCMYK, ColorSpaceYCCK:
		indexed = info.QuantizeColors
	default:
		return fmt.Errorf("bmp: unsupported color space %d", info.ColorSpace)
	}

	if info.QuantizeColors {
		if err := validateColormapForSpace(info.Colormap, info.ColorSpace, "bmp"); err != nil {
			return err
		}
	}
	if _, err := expectedInputRowBytes(info); err != nil {
		return fmt.Errorf("bmp: %w", err)
	}

	var rawRow int64
	if indexed {
		rawRow = int64(info.Width)
	} else {
		rawRow = int64(info.Width) * 3
	}
	paddedRow := (rawRow + 3) &^ 3
	_, cmapEntries := bmpHeaderLayout(info)
	colorEntrySize := int64(4)
	dibHeaderSize := int64(40)
	if b.os2 {
		colorEntrySize = 3
		dibHeaderSize = 12
	}
	headerSize := int64(14) + dibHeaderSize + int64(cmapEntries)*colorEntrySize
	maxInt := int64(int(^uint(0) >> 1))
	if paddedRow <= 0 || paddedRow > math.MaxUint32 || paddedRow > maxInt ||
		int64(info.Height) > (math.MaxUint32-headerSize)/paddedRow {
		return fmt.Errorf("bmp: image %dx%d exceeds 32-bit BMP size limit", info.Width, info.Height)
	}
	rowWidth := int(paddedRow)
	if int64(info.Height) > maxInt/paddedRow {
		return fmt.Errorf("bmp: image %dx%d exceeds memory buffer limit", info.Width, info.Height)
	}
	// Allocate one flat pixel buffer sliced into row views to avoid per-row
	// heap allocation overhead on narrow tall images.
	flat := make([]byte, info.Height*rowWidth) // zeroed => padding bytes are 0
	rows := make([][]byte, info.Height)
	for i := range rows {
		rows[i] = flat[i*rowWidth : (i+1)*rowWidth]
	}
	b.w = w
	b.info = info
	b.indexed = indexed
	b.rowWidth = rowWidth
	b.rows = rows
	b.rowIdx = 0
	return nil
}

// WriteScanline buffers one row of pixel data. For 24-bit RGB output, pixels
// are converted from RGB to BGR order as required by BMP. For 8-bit grayscale
// or quantized output, palette indices are copied directly into the 8-bit row.
func (b *bmpWriter) WriteScanline(line []byte) error {
	if b.info == nil {
		return fmt.Errorf("bmp: writer not started")
	}
	if b.rowIdx >= b.info.Height {
		return fmt.Errorf("bmp: too many scanlines")
	}
	need, err := expectedInputRowBytes(b.info)
	if err != nil {
		return fmt.Errorf("bmp: %w", err)
	}
	if len(line) < need {
		return fmt.Errorf("bmp: scanline has %d bytes, want at least %d", len(line), need)
	}

	row := b.rows[b.rowIdx]
	b.rowIdx++

	if b.indexed {
		copy(row[:b.info.Width], line[:b.info.Width])
		return nil
	}

	rgb := rgbScanline(line, b.info.Width, b.info.ColorSpace, b.info.InvertedCMYK)
	for i := 0; i < b.info.Width; i++ {
		row[i*3+0] = rgb[i*3+2] // B
		row[i*3+1] = rgb[i*3+1] // G
		row[i*3+2] = rgb[i*3+0] // R
	}
	return nil
}

// Finish writes the BMP file header, optional color table, and pixel data
// in bottom-up row order.
func (b *bmpWriter) Finish() error {
	if b.info == nil {
		return fmt.Errorf("bmp: writer not started")
	}
	bitsPerPixel, cmapEntries := b.headerLayout()

	colorEntrySize := 4
	dibHeaderSize := 40
	if b.os2 {
		colorEntrySize = 3
		dibHeaderSize = 12
	}
	headerSize := uint32(14 + dibHeaderSize + cmapEntries*colorEntrySize)
	imageSize := uint32(b.rowWidth) * uint32(b.info.Height)
	fileSize := headerSize + imageSize

	if err := b.writeFileHeader(fileSize, headerSize); err != nil {
		return err
	}
	if b.os2 {
		if err := b.writeOS2CoreHeader(bitsPerPixel); err != nil {
			return err
		}
	} else if err := b.writeWindowsInfoHeader(bitsPerPixel, cmapEntries); err != nil {
		return err
	}

	// --- Color table (if needed) ---
	if cmapEntries > 0 {
		if err := b.writeColormap(cmapEntries, colorEntrySize); err != nil {
			return err
		}
	}

	// --- Pixel data (bottom-up) ---
	for row := b.info.Height - 1; row >= 0; row-- {
		if _, err := b.w.Write(b.rows[row]); err != nil {
			return fmt.Errorf("bmp: writing pixel data: %w", err)
		}
	}

	if flusher, ok := b.w.(interface{ Flush() error }); ok {
		return flusher.Flush()
	}
	return nil
}

func (b *bmpWriter) headerLayout() (bitsPerPixel, cmapEntries int) {
	return bmpHeaderLayout(b.info)
}

func bmpHeaderLayout(info *ImageInfo) (bitsPerPixel, cmapEntries int) {
	switch info.ColorSpace {
	case ColorSpaceGrayscale:
		return 8, 256
	case ColorSpaceRGB, ColorSpaceYCbCr, ColorSpaceBigGamutYCbCr, ColorSpaceCMYK, ColorSpaceYCCK:
		if info.QuantizeColors {
			return 8, 256
		}
		return 24, 0
	default:
		return 0, 0
	}
}

func (b *bmpWriter) writeFileHeader(fileSize, pixelOffset uint32) error {
	fileHeader := make([]byte, 14)
	fileHeader[0] = 'B'
	fileHeader[1] = 'M'
	binary.LittleEndian.PutUint32(fileHeader[2:6], fileSize)
	// bfReserved1, bfReserved2 = 0
	binary.LittleEndian.PutUint32(fileHeader[10:14], pixelOffset)
	if _, err := b.w.Write(fileHeader); err != nil {
		return fmt.Errorf("bmp: writing file header: %w", err)
	}
	return nil
}

func (b *bmpWriter) writeWindowsInfoHeader(bitsPerPixel, cmapEntries int) error {
	infoHeader := make([]byte, 40)
	binary.LittleEndian.PutUint32(infoHeader[0:4], 40) // biSize
	binary.LittleEndian.PutUint32(infoHeader[4:8], uint32(b.info.Width))
	binary.LittleEndian.PutUint32(infoHeader[8:12], uint32(b.info.Height))
	binary.LittleEndian.PutUint16(infoHeader[12:14], 1) // biPlanes
	binary.LittleEndian.PutUint16(infoHeader[14:16], uint16(bitsPerPixel))
	// biCompression = 0 (BI_RGB)
	// biSizeImage = 0 (correct for uncompressed)
	switch b.info.DensityUnit {
	case 1: // dots/inch -> dots/meter (matching libjpeg wrbmp.c)
		const maxInchDensity = (math.MaxUint64 - 127) / 10000
		if b.info.XDensity > 0 {
			var xppm uint64 = math.MaxUint32
			if uint64(b.info.XDensity) <= maxInchDensity {
				xppm = (uint64(b.info.XDensity)*10000 + 127) / 254
				if xppm > math.MaxUint32 {
					xppm = math.MaxUint32
				}
			}
			binary.LittleEndian.PutUint32(infoHeader[24:28], uint32(xppm))
		}
		if b.info.YDensity > 0 {
			var yppm uint64 = math.MaxUint32
			if uint64(b.info.YDensity) <= maxInchDensity {
				yppm = (uint64(b.info.YDensity)*10000 + 127) / 254
				if yppm > math.MaxUint32 {
					yppm = math.MaxUint32
				}
			}
			binary.LittleEndian.PutUint32(infoHeader[28:32], uint32(yppm))
		}
	case 2: // dots/cm -> dots/meter
		const maxCmDensity = math.MaxUint64 / 100
		if b.info.XDensity > 0 {
			var xppm uint64 = math.MaxUint32
			if uint64(b.info.XDensity) <= maxCmDensity {
				xppm = uint64(b.info.XDensity) * 100
				if xppm > math.MaxUint32 {
					xppm = math.MaxUint32
				}
			}
			binary.LittleEndian.PutUint32(infoHeader[24:28], uint32(xppm))
		}
		if b.info.YDensity > 0 {
			var yppm uint64 = math.MaxUint32
			if uint64(b.info.YDensity) <= maxCmDensity {
				yppm = uint64(b.info.YDensity) * 100
				if yppm > math.MaxUint32 {
					yppm = math.MaxUint32
				}
			}
			binary.LittleEndian.PutUint32(infoHeader[28:32], uint32(yppm))
		}
	}
	binary.LittleEndian.PutUint32(infoHeader[32:36], uint32(cmapEntries))
	if _, err := b.w.Write(infoHeader); err != nil {
		return fmt.Errorf("bmp: writing info header: %w", err)
	}
	return nil
}

func (b *bmpWriter) writeOS2CoreHeader(bitsPerPixel int) error {
	coreHeader := make([]byte, 12)
	binary.LittleEndian.PutUint32(coreHeader[0:4], 12) // bcSize
	binary.LittleEndian.PutUint16(coreHeader[4:6], uint16(b.info.Width))
	binary.LittleEndian.PutUint16(coreHeader[6:8], uint16(b.info.Height))
	binary.LittleEndian.PutUint16(coreHeader[8:10], 1) // bcPlanes
	binary.LittleEndian.PutUint16(coreHeader[10:12], uint16(bitsPerPixel))
	if _, err := b.w.Write(coreHeader); err != nil {
		return fmt.Errorf("bmp: writing OS/2 core header: %w", err)
	}
	return nil
}

// writeColormap writes the BMP color table. Windows entries are BGR0; OS/2
// entries are BGR.
func (b *bmpWriter) writeColormap(cmapEntries, entrySize int) error {
	entry := make([]byte, entrySize)

	if b.info.QuantizeColors && b.info.Colormap != nil {
		cm := b.info.Colormap
		switch b.info.ColorSpace {
		case ColorSpaceGrayscale:
			map0 := cm.Maps[0]
			for i := 0; i < cmapEntries; i++ {
				var v byte
				if i < cm.NumColors {
					v = map0[i]
				} else if i < 256 {
					v = byte(i)
				}
				entry[0] = v
				entry[1] = v
				entry[2] = v
				if _, err := b.w.Write(entry); err != nil {
					return fmt.Errorf("bmp: writing colormap: %w", err)
				}
			}
		case ColorSpaceRGB, ColorSpaceYCbCr, ColorSpaceBigGamutYCbCr, ColorSpaceCMYK, ColorSpaceYCCK:
			rgbMap := rgbColormap(cm, b.info.ColorSpace, b.info.InvertedCMYK)
			map0 := rgbMap.Maps[0]
			map1 := rgbMap.Maps[1]
			map2 := rgbMap.Maps[2]
			for i := 0; i < cmapEntries; i++ {
				if i < rgbMap.NumColors {
					entry[0] = map2[i] // B
					entry[1] = map1[i] // G
					entry[2] = map0[i] // R
				} else {
					entry[0] = 128
					entry[1] = 128
					entry[2] = 128
				}
				if _, err := b.w.Write(entry); err != nil {
					return fmt.Errorf("bmp: writing colormap: %w", err)
				}
			}
		}
	} else {
		// Linear grayscale palette
		for i := 0; i < cmapEntries; i++ {
			v := byte(i)
			entry[0] = v
			entry[1] = v
			entry[2] = v
			if _, err := b.w.Write(entry); err != nil {
				return fmt.Errorf("bmp: writing colormap: %w", err)
			}
		}
	}
	return nil
}
