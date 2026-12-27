package djpeg

import (
	"fmt"
	"math"
)

// ReadScanlines reads decoded scanlines into caller-provided row buffers.
func (d *Decoder) ReadScanlines(rows [][]byte) (int, error) {
	if err := d.ensureEngine(); err != nil {
		return 0, err
	}
	if d.opts.Context != nil {
		if err := d.opts.Context.Err(); err != nil {
			return 0, wrapDecodeError("read scanlines", err)
		}
	}
	if !d.started || d.finished {
		return 0, fmt.Errorf("%w: StartDecompress must be called before ReadScanlines", ErrInvalidOption)
	}
	if d.opts.RawDataOut {
		return 0, fmt.Errorf("%w: raw data output requires ReadRawData", ErrInvalidOption)
	}
	if d.opts.BufferedImage && !d.outputPass {
		return 0, fmt.Errorf("%w: buffered image output requires StartOutput", ErrInvalidOption)
	}
	cfg := &d.output
	if cfg.Width == 0 && cfg.Height == 0 {
		cfg = &d.header
	}
	if cfg.Stride > 0 {
		for i, row := range rows {
			if len(row) < cfg.Stride {
				return 0, fmt.Errorf("%w: scanline %d has %d bytes, want at least %d", ErrInvalidOption, i, len(row), cfg.Stride)
			}
		}
	}
	if d.opts.ProgressMonitor != nil {
		d.reportProgress(d.OutputScanline(), cfg.Height)
	}
	if d.scaled != nil {
		rowsRead := 0
		for rowsRead < len(rows) && d.scaledNextRow < d.scaled.Rect.Dy() {
			if rowsRead&15 == 15 && d.opts.Context != nil {
				if err := d.opts.Context.Err(); err != nil {
					return rowsRead, wrapDecodeError("read scanlines", err)
				}
			}
			src := d.scaled.Pix[d.scaledNextRow*d.scaled.Stride : d.scaledNextRow*d.scaled.Stride+d.scaled.Stride]
			if d.cropActive {
				offset := d.cropX * cfg.Components
				src = src[offset : offset+cfg.Stride]
			}
			copy(rows[rowsRead], src)
			rowsRead++
			d.scaledNextRow++
		}
		return rowsRead, nil
	}
	if d.cropActive {
		fullStride := d.dec.OutputWidth() * cfg.Components
		if fullStride <= 0 || len(rows) == 0 {
			return 0, nil
		}
		remaining := cfg.Height - d.OutputScanline()
		if remaining <= 0 {
			return 0, nil
		}
		wantTotal := len(rows)
		if wantTotal > remaining {
			wantTotal = remaining
		}
		const maxCropBatch = 16
		batchSize := wantTotal
		if batchSize > maxCropBatch {
			batchSize = maxCropBatch
		}
		if err := d.checkAdditionalRasterMemory(d.dec.OutputWidth(), batchSize, cfg.PixelFormat, "crop scanline buffer"); err != nil {
			return 0, err
		}
		buf := make([]byte, batchSize*fullStride)
		fullRows := make([][]byte, batchSize)
		for i := range fullRows {
			fullRows[i] = buf[i*fullStride : (i+1)*fullStride]
		}
		offset := d.cropX * cfg.Components
		totalRead := 0
		for totalRead < wantTotal {
			step := wantTotal - totalRead
			if step > batchSize {
				step = batchSize
			}
			n, err := d.dec.ReadScanlines(fullRows[:step])
			for i := 0; i < n; i++ {
				copy(rows[totalRead+i], fullRows[i][offset:offset+cfg.Stride])
			}
			totalRead += n
			if err != nil {
				return totalRead, wrapDecodeError("read scanlines", err)
			}
			if n == 0 {
				break
			}
		}
		return totalRead, nil
	}
	n, err := d.dec.ReadScanlines(rows)
	if err != nil {
		return n, wrapDecodeError("read scanlines", err)
	}
	return n, nil
}

// CropScanline restricts subsequent scanline output to a horizontal region.
func (d *Decoder) CropScanline(xOffset, width int) (int, int, error) {
	if err := d.ensureEngine(); err != nil {
		return 0, 0, err
	}
	if d.opts.RawDataOut {
		return 0, 0, fmt.Errorf("%w: raw data output does not support CropScanline", ErrInvalidOption)
	}
	if xOffset < 0 || width <= 0 {
		return 0, 0, fmt.Errorf("%w: crop x offset must be non-negative and width must be positive", ErrInvalidOption)
	}
	if !d.started || d.finished || d.output.Width == 0 || d.output.Height == 0 {
		return 0, 0, fmt.Errorf("%w: crop requires StartDecompress", ErrInvalidOption)
	}
	if d.cropActive {
		return 0, 0, fmt.Errorf("%w: crop is already configured", ErrInvalidOption)
	}
	if d.OutputScanline() != 0 {
		return 0, 0, fmt.Errorf("%w: crop must be configured before reading scanlines", ErrInvalidOption)
	}
	if xOffset >= d.output.Width {
		return 0, 0, fmt.Errorf("%w: crop x offset is outside the output image", ErrInvalidOption)
	}
	if width > d.output.Width-xOffset {
		width = d.output.Width - xOffset
	}
	d.cropActive = true
	d.cropX = xOffset
	d.cropWidth = width
	d.output.Width = width
	d.output.Stride = width * d.output.Components
	return xOffset, width, nil
}

// SkipScanlines skips output scanlines using libjpeg-style naming.
func (d *Decoder) SkipScanlines(numLines int) (int, error) {
	if err := d.ensureEngine(); err != nil {
		return 0, err
	}
	if d.opts.Context != nil {
		if err := d.opts.Context.Err(); err != nil {
			return 0, wrapDecodeError("skip scanlines", err)
		}
	}
	if !d.started || d.finished {
		return 0, fmt.Errorf("%w: StartDecompress must be called before SkipScanlines", ErrInvalidOption)
	}
	if d.opts.RawDataOut {
		return 0, fmt.Errorf("%w: raw data output requires ReadRawData", ErrInvalidOption)
	}
	if d.opts.BufferedImage && !d.outputPass {
		return 0, fmt.Errorf("%w: buffered image output requires StartOutput", ErrInvalidOption)
	}
	if numLines < 0 {
		return 0, fmt.Errorf("%w: scanline count must be non-negative", ErrInvalidOption)
	}
	if numLines == 0 {
		return 0, nil
	}
	d.reportProgress(d.OutputScanline(), d.OutputConfig().Height)
	if d.scaled != nil {
		remaining := d.scaled.Rect.Dy() - d.scaledNextRow
		if numLines > remaining {
			numLines = remaining
		}
		d.scaledNextRow += numLines
		return numLines, nil
	}
	n, err := d.dec.SkipScanlines(numLines)
	if err != nil {
		return n, wrapDecodeError("skip scanlines", err)
	}
	return n, nil
}

// StartOutput starts one buffered-image output pass. It mirrors libjpeg's
// jpeg_start_output at the facade level by replaying the completed
// decoder-buffered raster or raw component output (intermediate partial
// progressive passes are not reconstructed separately).
func (d *Decoder) StartOutput(scanNumber int) (bool, error) {
	if err := d.ensureEngine(); err != nil {
		return false, err
	}
	if !d.opts.BufferedImage {
		return false, fmt.Errorf("%w: StartOutput requires WithBufferedImage", ErrInvalidOption)
	}
	if !d.started || d.finished || (d.scaled == nil && d.rawBufferedRows == nil) {
		return false, fmt.Errorf("%w: StartDecompress must be called before StartOutput", ErrInvalidOption)
	}
	if d.outputPass {
		return false, fmt.Errorf("%w: FinishOutput must be called before starting another output pass", ErrInvalidOption)
	}
	if scanNumber <= 0 {
		scanNumber = 1
	}
	inputScan := d.InputScanNumber()
	if d.InputComplete() && inputScan > 0 && scanNumber > inputScan {
		scanNumber = inputScan
	}
	d.outputScan = scanNumber
	d.scaledNextRow = 0
	d.rawBufferedNext = 0
	d.outputPass = true
	return true, nil
}

// FinishOutput finishes the current buffered-image output pass. It mirrors
// libjpeg's jpeg_finish_output at the facade level.
func (d *Decoder) FinishOutput() (bool, error) {
	if err := d.ensureEngine(); err != nil {
		return false, err
	}
	if !d.opts.BufferedImage {
		return false, fmt.Errorf("%w: FinishOutput requires WithBufferedImage", ErrInvalidOption)
	}
	if !d.outputPass || d.finished {
		return false, fmt.Errorf("%w: StartOutput must be called before FinishOutput", ErrInvalidOption)
	}
	d.outputPass = false
	return true, nil
}

// OutputScanline returns the next output scanline index.
func (d *Decoder) OutputScanline() int {
	if d == nil {
		return 0
	}
	if d.scaled != nil {
		return d.scaledNextRow
	}
	if d.rawBufferedRows != nil {
		scanline := d.rawBufferedNext * d.RawDataLinesPerIMCURow()
		if d.output.Height > 0 && scanline > d.output.Height {
			return d.output.Height
		}
		return scanline
	}
	if d.dec == nil {
		return 0
	}
	return d.dec.OutputScanline()
}

// InputScanNumber returns the number of SOS markers seen by the input side.
func (d *Decoder) InputScanNumber() int {
	if d == nil {
		return 0
	}
	if d.inputScan > 0 {
		return d.inputScan
	}
	if d.dec == nil {
		return 0
	}
	return d.dec.InputScanNumber()
}

// OutputScanNumber returns the nominal scan number being displayed.
func (d *Decoder) OutputScanNumber() int {
	if d == nil {
		return 0
	}
	if d.outputScan > 0 {
		return d.outputScan
	}
	if d.dec == nil {
		return 0
	}
	return d.dec.OutputScanNumber()
}

// InputComplete reports whether the JPEG input has been fully consumed.
func (d *Decoder) InputComplete() bool {
	if d == nil {
		return false
	}
	if d.inputComplete {
		return true
	}
	if d.dec == nil {
		return false
	}
	return d.dec.InputComplete()
}

// HasMultipleScans reports whether the JPEG header indicates multiple scans.
func (d *Decoder) HasMultipleScans() bool {
	if d == nil || d.dec == nil {
		return false
	}
	return d.dec.HasMultipleScans()
}

func (d *Decoder) reportProgress(counter, limit int) {
	if d.opts.ProgressMonitor == nil {
		return
	}
	if counter < 0 {
		counter = 0
	}
	if limit < 0 {
		limit = 0
	}
	if limit > 0 && counter > limit {
		counter = limit
	}
	d.opts.ProgressMonitor(Progress{
		PassCounter:     int64(counter),
		PassLimit:       int64(limit),
		CompletedPasses: 0,
		TotalPasses:     1,
	})
}

func (d *Decoder) readAndScaleStartedDecoder(base Config, width, height int) (*Raster, error) {
	if base.PixelFormat == PixelFormatUnknown {
		return nil, fmt.Errorf("%w: unsupported output pixel format %s", ErrUnsupported, base.PixelFormat)
	}
	if err := d.checkAdditionalRasterMemory(base.Width, base.Height, base.PixelFormat, "buffered raster"); err != nil {
		return nil, err
	}
	raster := NewRaster(base.Width, base.Height, base.PixelFormat)
	if raster.Format == PixelFormatUnknown {
		return nil, fmt.Errorf("%w: raster dimensions %dx%d overflow", ErrMemoryLimit, base.Width, base.Height)
	}
	var rowBatch [32][]byte
	for y := 0; y < base.Height; {
		if d.opts.Context != nil {
			if err := d.opts.Context.Err(); err != nil {
				return nil, wrapDecodeError("read scanlines", err)
			}
		}
		step := base.Height - y
		if step > len(rowBatch) {
			step = len(rowBatch)
		}
		for i := 0; i < step; i++ {
			off := (y + i) * raster.Stride
			rowBatch[i] = raster.Pix[off : off+raster.Stride]
		}
		n, err := d.dec.ReadScanlines(rowBatch[:step])
		if err != nil {
			return nil, wrapDecodeError("read scanlines", err)
		}
		if n == 0 {
			break
		}
		y += n
	}
	if err := d.dec.FinishDecompress(); err != nil {
		return nil, wrapDecodeError("finish decompress", err)
	}
	d.internalDone = true
	if width != base.Width || height != base.Height {
		// raster stays live while the scaled copy is allocated.
		extra := rasterByteSize(raster)
		if d.opts.MaxMemoryBytes > 0 {
			ch := int64(base.PixelFormat.Channels())
			if width > 0 && height > 0 && ch > 0 {
				rowBytes := int64(width) * ch
				if int64(height) > (math.MaxInt64-extra)/rowBytes {
					return nil, fmt.Errorf("%w: scaled raster dimensions %dx%d overflow memory limit %d",
						ErrMemoryLimit, width, height, d.opts.MaxMemoryBytes)
				}
				if err := d.checkAdditionalMemory(extra+int64(height)*rowBytes, "scaled raster"); err != nil {
					return nil, err
				}
			}
		}
	}
	scaled, err := scaleRasterNearest(raster, width, height, d.opts.Context)
	if err != nil {
		return nil, err
	}
	return scaled, nil
}
