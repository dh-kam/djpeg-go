package decoder

import (
	"errors"
	"fmt"
)

// ReadRawData returns decoded downsampled component planes. It requires
// raw_data_out mode and advances OutputScanline to the end of the image,
// matching an all-at-once jpeg_read_raw_data facade.
func (dec *Decoder) ReadRawData() ([]RawComponent, error) {
	if err := dec.checkContext(); err != nil {
		return nil, err
	}
	if dec.p.State() != parserStateRawOK {
		return nil, errBadState
	}
	info := dec.p.FrameInfo()
	if info.OutputScanline >= info.OutputHeight {
		return nil, nil
	}
	if !dec.allDecoded {
		for dec.currentIMCURow < dec.totalIMCURows {
			if err := dec.decodeIMCURow(); err != nil {
				return nil, err
			}
			dec.currentIMCURow++
		}
		dec.allDecoded = true
		dec.mcu = nil
		dec.releaseScanData()
	}

	if dec.rawRowReserved > 0 {
		dec.mem.release(dec.rawRowReserved)
		dec.rawRowReserved = 0
	}
	out, reserved, err := dec.rawComponentsForIMCURows(0, info.TotalIMCURows)
	if err != nil {
		return nil, err
	}
	dec.rawRowReserved = reserved
	dec.p.SetOutputScanline(info.OutputHeight)
	return out, nil
}

// ReadRawDataRows returns one iMCU row of decoded downsampled component
// planes. It mirrors a single jpeg_read_raw_data call and returns the number
// of output scanlines consumed.
func (dec *Decoder) ReadRawDataRows(maxLines int) ([]RawComponent, int, error) {
	if err := dec.checkContext(); err != nil {
		return nil, 0, err
	}
	if dec.p.State() != parserStateRawOK {
		return nil, 0, errBadState
	}
	linesPerIMCU := dec.RawDataLinesPerIMCURow()
	if linesPerIMCU <= 0 || maxLines < linesPerIMCU {
		return nil, 0, errors.New("jpeg: raw data buffer too small")
	}
	info := dec.p.FrameInfo()
	if info.OutputScanline >= info.OutputHeight {
		return nil, 0, nil
	}

	// For a single-component sequential scan with VSampFactor > 1, each scan
	// MCU row covers one block row while one iMCU row covers VSampFactor rows.
	scanRowsPerIMCU := 1
	if dec.scan.CompsInScan == 1 && info.NumComponents == 1 && dec.scan.Comps[0].Valid {
		c0 := &dec.scan.Comps[0]
		if c0.MCUHeight > 0 && c0.VSampFactor > c0.MCUHeight {
			scanRowsPerIMCU = c0.VSampFactor / c0.MCUHeight
		}
	}

	iMCURow := info.OutputScanline / linesPerIMCU
	targetScanRow := (iMCURow + 1) * scanRowsPerIMCU
	if targetScanRow > dec.totalIMCURows {
		targetScanRow = dec.totalIMCURows
	}
	if !dec.allDecoded {
		for dec.currentIMCURow < targetScanRow {
			if err := dec.decodeIMCURow(); err != nil {
				return nil, 0, err
			}
			dec.currentIMCURow++
		}
		if dec.currentIMCURow >= dec.totalIMCURows {
			dec.allDecoded = true
			dec.mcu = nil
			dec.releaseScanData()
		}
	}

	// Release previous transient row output charge before reserving the next row.
	if dec.rawRowReserved > 0 {
		dec.mem.release(dec.rawRowReserved)
		dec.rawRowReserved = 0
	}
	out, reserved, err := dec.rawComponentsForIMCURows(iMCURow, iMCURow+1)
	if err != nil {
		return nil, 0, err
	}
	dec.rawRowReserved = reserved
	dec.p.AdvanceOutputScanline(linesPerIMCU)
	return out, linesPerIMCU, nil
}

func (dec *Decoder) rawComponentsForIMCURows(startIMCURow, endIMCURow int) ([]RawComponent, int64, error) {
	components := dec.Components()
	out := make([]RawComponent, 0, len(components))
	var reserved int64
	for i, comp := range components {
		if err := dec.checkContext(); err != nil {
			dec.mem.release(reserved)
			return nil, 0, err
		}
		if i >= len(dec.componentBuf) {
			continue
		}
		rows := dec.componentBuf[i]
		if len(rows) == 0 || len(rows[0]) == 0 {
			continue
		}
		vFactor := comp.VSampFactor
		if vFactor <= 0 {
			for s := 0; s < dec.scan.CompsInScan; s++ {
				if dec.scan.Comps[s].Valid && dec.scan.Comps[s].ComponentIndex == i {
					vFactor = dec.scan.Comps[s].MCUHeight
					break
				}
			}
		}
		rowStart := startIMCURow * vFactor * comp.DCTVScaledSize
		rowEnd := endIMCURow * vFactor * comp.DCTVScaledSize
		if rowStart < 0 {
			rowStart = 0
		}
		if rowEnd > len(rows) {
			rowEnd = len(rows)
		}
		if comp.DownsampledHeight > 0 && rowEnd > comp.DownsampledHeight {
			rowEnd = comp.DownsampledHeight
		}
		if rowStart > rowEnd {
			rowStart = rowEnd
		}
		height := rowEnd - rowStart
		stride := len(rows[0])
		pixLen, err := checkedBufferLen(height, stride)
		if err != nil {
			dec.mem.release(reserved)
			return nil, 0, err
		}
		if err := dec.reserveMemory(int64(pixLen), fmt.Sprintf("raw component %d output", i)); err != nil {
			dec.mem.release(reserved)
			return nil, 0, err
		}
		reserved += int64(pixLen)
		pix := make([]byte, pixLen)
		for y := 0; y < height; y++ {
			if y&15 == 15 {
				if err := dec.checkContext(); err != nil {
					dec.mem.release(reserved)
					return nil, 0, err
				}
			}
			copy(pix[y*stride:(y+1)*stride], rows[rowStart+y])
		}
		width := comp.DownsampledWidth
		if width <= 0 || width > stride {
			width = stride
		}
		out = append(out, RawComponent{
			Component: comp,
			Width:     width,
			Height:    height,
			Stride:    stride,
			Pix:       pix,
		})
	}
	return out, reserved, nil
}
