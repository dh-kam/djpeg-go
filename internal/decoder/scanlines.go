package decoder

import (
	"errors"
	"io"

	"github.com/dh-kam/djpeg-go/internal/domain"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

func (dec *Decoder) ReadScanlines(scanlines [][]uint8) (int, error) {
	return dec.d.ReadScanlines(scanlines)
}

func (dec *Decoder) readScanlines(_ *marker.Decompressor, scanlines [][]uint8) (int, error) {
	if dec.d.GlobalState != marker.DStateScanning {
		return 0, marker.ErrBadState
	}
	if dec.d.OutputScanline >= dec.d.OutputHeight {
		return 0, nil
	}
	maxLines := len(scanlines)
	rowsRead := 0
	if !dec.allDecoded {
		for dec.currentIMCURow < dec.totalIMCURows {
			dec.decodeIMCURow()
			dec.currentIMCURow++
		}
		dec.allDecoded = true
		dec.rowGroupCtr = 0
		dec.rowGroupsAvail = dec.d.OutputHeight
	}
	for rowsRead < maxLines && dec.d.OutputScanline < dec.d.OutputHeight {
		dec.renderer.Row(dec.componentBuf, dec.rowGroupCtr, scanlines[rowsRead])
		rowsRead++
		dec.d.OutputScanline++
		dec.rowGroupCtr++
	}
	return rowsRead, nil
}

// SkipScanlines skips output scanlines by decoding them into a discard buffer.
func (dec *Decoder) SkipScanlines(numLines int) (int, error) {
	if numLines < 0 {
		return 0, errors.New("jpeg: negative scanline count")
	}
	if dec.d.GlobalState != marker.DStateScanning {
		return 0, marker.ErrBadState
	}
	remaining := dec.d.OutputHeight - dec.d.OutputScanline
	if numLines > remaining {
		numLines = remaining
	}
	if numLines == 0 {
		return 0, nil
	}
	stride := dec.d.OutputWidth * dec.d.OutputComponents
	if stride <= 0 {
		return 0, nil
	}

	const maxBatchRows = 16
	batchRows := numLines
	if batchRows > maxBatchRows {
		batchRows = maxBatchRows
	}
	buf := make([]byte, batchRows*stride)
	rows := make([][]byte, batchRows)
	for i := range rows {
		rows[i] = buf[i*stride : (i+1)*stride]
	}

	skipped := 0
	for skipped < numLines {
		want := numLines - skipped
		if want > batchRows {
			want = batchRows
		}
		n, err := dec.ReadScanlines(rows[:want])
		skipped += n
		if err != nil {
			return skipped, err
		}
		if n == 0 {
			break
		}
	}
	return skipped, nil
}

func (dec *Decoder) FinishDecompress() error {
	err := dec.d.FinishDecompress()
	if err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			dec.releaseDecodeBuffers()
			return nil
		}
		if err.Error() == "jpeg: data source suspension" {
			dec.releaseDecodeBuffers()
			return nil
		}
		return err
	}
	dec.releaseDecodeBuffers()
	return nil
}

// ReleaseDecodeBuffers drops decoder-owned scratch buffers after callers finish reading output.
func (dec *Decoder) ReleaseDecodeBuffers() {
	dec.releaseDecodeBuffers()
}

func (dec *Decoder) releaseDecodeBuffers() {
	dec.scanData = nil
	dec.mcu = nil
	dec.idct = nil
	dec.outputBuf = [16]domain.BlockRow{}
	dec.blocks = nil
	dec.quantTables = nil
	dec.renderer = nil
	dec.componentBuf = nil
	dec.rowGroupCtr = 0
	dec.rowGroupsAvail = 0
	dec.currentIMCURow = 0
	dec.totalIMCURows = 0
	dec.allDecoded = false
	dec.mem.reset()
}
