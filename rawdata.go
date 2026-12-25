package djpeg

import (
	"fmt"

	internaldecoder "github.com/dh-kam/djpeg-go/internal/decoder"
)

// ReadRawData returns decoded downsampled component planes. It requires
// WithRawDataOutput and StartDecompress, and mirrors libjpeg's raw_data_out /
// jpeg_read_raw_data path at the facade level.
func (d *Decoder) ReadRawData() ([]RawComponent, error) {
	if err := d.ensureEngine(); err != nil {
		return nil, err
	}
	if d.opts.Context != nil {
		if err := d.opts.Context.Err(); err != nil {
			return nil, wrapDecodeError("read raw data", err)
		}
	}
	if !d.opts.RawDataOut {
		return nil, fmt.Errorf("%w: raw data output was not enabled", ErrInvalidOption)
	}
	if !d.started || d.finished {
		return nil, fmt.Errorf("%w: StartDecompress must be called before ReadRawData", ErrInvalidOption)
	}
	if d.opts.BufferedImage && !d.outputPass {
		return nil, fmt.Errorf("%w: buffered raw data output requires StartOutput", ErrInvalidOption)
	}
	d.reportProgress(d.OutputScanline(), d.OutputConfig().Height)
	if d.rawBufferedRows != nil {
		if err := d.checkAdditionalMemory(rawComponentsByteSize(d.rawBufferedAll), "buffered raw data clone"); err != nil {
			return nil, err
		}
		d.rawBufferedNext = len(d.rawBufferedRows)
		return cloneRawComponents(d.rawBufferedAll), nil
	}
	internal, err := d.dec.ReadRawData()
	if err != nil {
		return nil, wrapDecodeError("read raw data", err)
	}
	var rawBytes int64
	for _, comp := range internal {
		rawBytes += int64(len(comp.Pix))
	}
	if err := d.checkAdditionalMemory(rawBytes, "raw data output"); err != nil {
		return nil, err
	}
	return convertRawComponents(internal), nil
}

// RawDataLinesPerIMCURow returns the maxLines value required for one
// ReadRawDataRows call, matching libjpeg's max_v_samp_factor *
// min_DCT_v_scaled_size rule.
func (d *Decoder) RawDataLinesPerIMCURow() int {
	if d == nil {
		return 0
	}
	if d.dec != nil {
		if lines := d.dec.RawDataLinesPerIMCURow(); lines > 0 {
			return lines
		}
	}
	return d.header.MaxVSampFactor * d.header.MinDCTVScaledSize
}

// ReadRawDataRows returns one iMCU row of decoded downsampled component
// planes. It requires WithRawDataOutput and StartDecompress, and mirrors one
// libjpeg jpeg_read_raw_data call at the facade level. The returned row count
// is the number of output scanlines consumed.
func (d *Decoder) ReadRawDataRows(maxLines int) ([]RawComponent, int, error) {
	if err := d.ensureEngine(); err != nil {
		return nil, 0, err
	}
	if d.opts.Context != nil {
		if err := d.opts.Context.Err(); err != nil {
			return nil, 0, wrapDecodeError("read raw data", err)
		}
	}
	if !d.opts.RawDataOut {
		return nil, 0, fmt.Errorf("%w: raw data output was not enabled", ErrInvalidOption)
	}
	if !d.started || d.finished {
		return nil, 0, fmt.Errorf("%w: StartDecompress must be called before ReadRawDataRows", ErrInvalidOption)
	}
	if d.opts.BufferedImage && !d.outputPass {
		return nil, 0, fmt.Errorf("%w: buffered raw data output requires StartOutput", ErrInvalidOption)
	}
	linesPerIMCU := d.RawDataLinesPerIMCURow()
	if maxLines < linesPerIMCU {
		return nil, 0, fmt.Errorf("%w: raw data maxLines=%d, want at least %d", ErrInvalidOption, maxLines, linesPerIMCU)
	}
	d.reportProgress(d.OutputScanline(), d.OutputConfig().Height)
	if d.rawBufferedRows != nil {
		if d.rawBufferedNext >= len(d.rawBufferedRows) {
			return nil, 0, nil
		}
		row := d.rawBufferedRows[d.rawBufferedNext]
		if err := d.checkAdditionalMemory(rawComponentsByteSize(row), "buffered raw row clone"); err != nil {
			return nil, 0, err
		}
		components := cloneRawComponents(row)
		d.rawBufferedNext++
		return components, linesPerIMCU, nil
	}
	internal, rows, err := d.dec.ReadRawDataRows(maxLines)
	if err != nil {
		return nil, rows, wrapDecodeError("read raw data", err)
	}
	var rawBytes int64
	for _, comp := range internal {
		rawBytes += int64(len(comp.Pix))
	}
	if err := d.checkAdditionalMemory(rawBytes, "raw data row"); err != nil {
		return nil, 0, err
	}
	return convertRawComponents(internal), rows, nil
}

func (d *Decoder) bufferRawDataOutput() error {
	linesPerIMCU := d.RawDataLinesPerIMCURow()
	if linesPerIMCU <= 0 {
		return fmt.Errorf("%w: invalid raw data iMCU row height %d", ErrInvalidOption, linesPerIMCU)
	}
	for d.dec.OutputScanline() < d.dec.OutputHeight() {
		if d.opts.Context != nil {
			if err := d.opts.Context.Err(); err != nil {
				return wrapDecodeError("buffer raw data", err)
			}
		}
		internal, rows, err := d.dec.ReadRawDataRows(linesPerIMCU)
		if err != nil {
			return wrapDecodeError("buffer raw data", err)
		}
		if rows == 0 {
			break
		}
		var rowBytes int64
		for _, comp := range internal {
			rowBytes += int64(len(comp.Pix))
		}
		// Both rawBufferedRows and rawBufferedAll retain a copy of each row.
		if err := d.checkAdditionalMemory(rowBytes*2, "buffered raw data"); err != nil {
			return err
		}
		components := convertRawComponents(internal)
		d.rawBufferedRows = append(d.rawBufferedRows, components)
		d.rawBufferedAll = appendRawComponents(d.rawBufferedAll, components)
	}
	if (d.dec.IsProgressive() || d.dec.HasMultipleScans()) && d.dec.InputComplete() {
		d.dec.ReleaseDecodeBuffers()
	} else {
		if err := d.dec.FinishDecompress(); err != nil {
			return wrapDecodeError("finish decompress", err)
		}
	}
	d.internalDone = true
	d.inputComplete = true
	d.rawBufferedNext = 0
	return nil
}

func convertRawComponents(internal []internaldecoder.RawComponent) []RawComponent {
	if len(internal) == 0 {
		return nil
	}
	out := make([]RawComponent, len(internal))
	for i, comp := range internal {
		pix := make([]byte, len(comp.Pix))
		copy(pix, comp.Pix)
		out[i] = RawComponent{
			Component: convertComponent(comp.Component),
			Width:     comp.Width,
			Height:    comp.Height,
			Stride:    comp.Stride,
			Pix:       pix,
		}
	}
	return out
}

func cloneRawComponents(components []RawComponent) []RawComponent {
	if len(components) == 0 {
		return nil
	}
	out := make([]RawComponent, len(components))
	for i, comp := range components {
		out[i] = comp
		out[i].Pix = append([]byte(nil), comp.Pix...)
	}
	return out
}

func appendRawComponents(dst, rows []RawComponent) []RawComponent {
	if len(rows) == 0 {
		return dst
	}
	if len(dst) == 0 {
		dst = make([]RawComponent, len(rows))
		for i, row := range rows {
			dst[i] = row
			dst[i].Pix = append([]byte(nil), row.Pix...)
		}
		return dst
	}
	for i, row := range rows {
		if i >= len(dst) {
			next := row
			next.Pix = append([]byte(nil), row.Pix...)
			dst = append(dst, next)
			continue
		}
		dst[i].Pix = append(dst[i].Pix, row.Pix...)
		dst[i].Height += row.Height
	}
	return dst
}

// ReadCoefficients returns quantized DCT coefficient blocks for each component.
// It mirrors libjpeg's jpeg_read_coefficients at the facade level.
func (d *Decoder) ReadCoefficients() ([]CoefficientComponent, error) {
	if err := d.ensureEngine(); err != nil {
		return nil, err
	}
	if d.opts.Context != nil {
		if err := d.opts.Context.Err(); err != nil {
			return nil, wrapDecodeError("read coefficients", err)
		}
	}
	if d.started || d.finished || d.internalDone {
		return nil, fmt.Errorf("%w: ReadCoefficients must be called before StartDecompress", ErrInvalidOption)
	}
	if d.opts.RawDataOut {
		return nil, fmt.Errorf("%w: coefficient output cannot be combined with raw data output", ErrInvalidOption)
	}
	if d.quantizationRequested() {
		return nil, fmt.Errorf("%w: coefficient output cannot be combined with quantized output", ErrInvalidOption)
	}
	if _, enabled, err := d.opts.scaleSize(); err != nil {
		return nil, err
	} else if enabled {
		return nil, fmt.Errorf("%w: coefficient output ignores scaled scanline output", ErrInvalidOption)
	}
	if d.header.Width == 0 || d.header.Height == 0 {
		if d.headerRead {
			if err := d.applyOptions(); err != nil {
				return nil, err
			}
			if err := d.syncHeaderFromDecoder(); err != nil {
				return nil, err
			}
		} else if _, err := d.ReadHeader(); err != nil {
			return nil, err
		}
	}
	if err := d.applyOptions(); err != nil {
		return nil, err
	}
	d.reportProgress(0, d.header.Height)
	internal, err := d.dec.ReadCoefficients()
	if err != nil {
		return nil, wrapDecodeError("read coefficients", err)
	}
	var coefBytes int64
	for _, comp := range internal {
		coefBytes += int64(len(comp.Blocks)) * 128
	}
	if err := d.checkAdditionalMemory(coefBytes, "coefficient output"); err != nil {
		return nil, err
	}
	out := make([]CoefficientComponent, len(internal))
	for i, comp := range internal {
		blocks := make([]CoefficientBlock, len(comp.Blocks))
		for j, block := range comp.Blocks {
			copy(blocks[j][:], block[:])
		}
		out[i] = CoefficientComponent{
			Component:      convertComponent(comp.Component),
			WidthInBlocks:  comp.WidthInBlocks,
			HeightInBlocks: comp.HeightInBlocks,
			Blocks:         blocks,
		}
	}
	d.dec.ReleaseDecodeBuffers()
	d.output = d.header
	d.internalDone = true
	d.inputComplete = true
	return out, nil
}
