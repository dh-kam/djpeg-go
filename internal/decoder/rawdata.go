package decoder

import (
	"errors"

	"github.com/dh-kam/djpeg-go/internal/marker"
)

// ReadRawData returns decoded downsampled component planes. It requires
// raw_data_out mode and advances OutputScanline to the end of the image,
// matching an all-at-once jpeg_read_raw_data facade.
func (dec *Decoder) ReadRawData() ([]RawComponent, error) {
	if dec.d.GlobalState != marker.DStateRawOK {
		return nil, marker.ErrBadState
	}
	if !dec.allDecoded {
		for dec.currentIMCURow < dec.totalIMCURows {
			dec.decodeIMCURow()
			dec.currentIMCURow++
		}
		dec.allDecoded = true
	}

	out := dec.rawComponentsForIMCURows(0, dec.totalIMCURows)
	dec.d.OutputScanline = dec.d.OutputHeight
	return out, nil
}

// ReadRawDataRows returns one iMCU row of decoded downsampled component
// planes. It mirrors a single jpeg_read_raw_data call and returns the number
// of output scanlines consumed.
func (dec *Decoder) ReadRawDataRows(maxLines int) ([]RawComponent, int, error) {
	if dec.d.GlobalState != marker.DStateRawOK {
		return nil, 0, marker.ErrBadState
	}
	linesPerIMCU := dec.RawDataLinesPerIMCURow()
	if maxLines < linesPerIMCU {
		return nil, 0, errors.New("jpeg: raw data buffer too small")
	}
	if dec.d.OutputScanline >= dec.d.OutputHeight || dec.currentIMCURow >= dec.totalIMCURows {
		return nil, 0, nil
	}

	iMCURow := dec.currentIMCURow
	if !dec.allDecoded {
		dec.decodeIMCURow()
	}
	dec.currentIMCURow++
	if dec.currentIMCURow >= dec.totalIMCURows {
		dec.allDecoded = true
	}

	out := dec.rawComponentsForIMCURows(iMCURow, iMCURow+1)
	dec.d.OutputScanline += linesPerIMCU
	return out, linesPerIMCU, nil
}

func (dec *Decoder) rawComponentsForIMCURows(startIMCURow, endIMCURow int) []RawComponent {
	components := dec.Components()
	out := make([]RawComponent, 0, len(components))
	for i, comp := range components {
		if i >= len(dec.componentBuf) {
			continue
		}
		markerComp := dec.d.Component(i)
		if markerComp == nil {
			continue
		}
		rows := dec.componentBuf[i]
		if len(rows) == 0 || len(rows[0]) == 0 {
			continue
		}
		rowStart := startIMCURow * markerComp.MCUHeight * markerComp.DCVScaledSize
		rowEnd := endIMCURow * markerComp.MCUHeight * markerComp.DCVScaledSize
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
		pix := make([]byte, height*stride)
		for y := 0; y < height; y++ {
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
	return out
}
