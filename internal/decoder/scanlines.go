package decoder

import (
	"errors"
	"io"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

func (dec *Decoder) ReadScanlines(scanlines [][]uint8) (int, error) {
	return dec.readScanlines(scanlines)
}

func (dec *Decoder) readScanlines(scanlines [][]uint8) (int, error) {
	if err := dec.checkContext(); err != nil {
		return 0, err
	}
	if dec.p.State() != parserStateScanning || dec.renderer == nil {
		return 0, errBadState
	}
	scanline := dec.p.OutputScanline()
	outputHeight := dec.outputHeight
	if scanline >= outputHeight {
		return 0, nil
	}
	maxLines := len(scanlines)
	rowsRead := 0
	if dec.streaming {
		rowsPerIMCU := dec.streamRowsPerIMCU
		lookahead := dec.streamLookahead
		totalIMCURows := dec.totalIMCURows
		curIMCU := dec.streamCurIMCU
		nextBound := dec.streamNextBoundary
		if scanline < nextBound-rowsPerIMCU || scanline >= nextBound+rowsPerIMCU {
			curIMCU = scanline / rowsPerIMCU
			nextBound = (curIMCU + 1) * rowsPerIMCU
		}
		for rowsRead < maxLines && scanline < outputHeight {
			if scanline >= nextBound {
				curIMCU++
				nextBound += rowsPerIMCU
			}
			needIMCURow := curIMCU + lookahead
			if needIMCURow >= totalIMCURows {
				needIMCURow = totalIMCURows - 1
			}
			for dec.currentIMCURow <= needIMCURow {
				if err := dec.decodeIMCURow(); err != nil {
					dec.streamCurIMCU = curIMCU
					dec.streamNextBoundary = nextBound
					if rowsRead > 0 {
						dec.p.AdvanceOutputScanline(rowsRead)
					}
					return rowsRead, err
				}
				dec.currentIMCURow++
			}
			dec.windowRenderer.RowWindow(dec.componentBuf, dec.planeHeights, scanline, scanlines[rowsRead])
			rowsRead++
			scanline++
		}
		dec.streamCurIMCU = curIMCU
		dec.streamNextBoundary = nextBound
		if rowsRead > 0 {
			dec.p.AdvanceOutputScanline(rowsRead)
		}
		if dec.currentIMCURow >= totalIMCURows && !dec.allDecoded {
			dec.allDecoded = true
			dec.releaseMCU()
			dec.releaseScanData()
		}
		return rowsRead, nil
	}
	if !dec.allDecoded {
		for dec.currentIMCURow < dec.totalIMCURows {
			if err := dec.decodeIMCURow(); err != nil {
				return 0, err
			}
			dec.currentIMCURow++
		}
		dec.allDecoded = true
		dec.releaseMCU()
		dec.releaseScanData()
		dec.rowGroupCtr = 0
		dec.rowGroupsAvail = outputHeight
	}
	for rowsRead < maxLines && scanline < outputHeight {
		if rowsRead&15 == 15 {
			if err := dec.checkContext(); err != nil {
				if rowsRead > 0 {
					dec.p.AdvanceOutputScanline(rowsRead)
				}
				return rowsRead, err
			}
		}
		dec.renderer.Row(dec.componentBuf, dec.rowGroupCtr, scanlines[rowsRead])
		rowsRead++
		scanline++
		dec.rowGroupCtr++
	}
	if rowsRead > 0 {
		dec.p.AdvanceOutputScanline(rowsRead)
	}
	return rowsRead, nil
}

// SkipScanlines skips output scanlines by decoding them into a discard buffer.
func (dec *Decoder) SkipScanlines(numLines int) (int, error) {
	if numLines < 0 {
		return 0, errors.New("jpeg: negative scanline count")
	}
	if dec.p.State() != parserStateScanning {
		return 0, errBadState
	}
	info := dec.p.FrameInfo()
	remaining := info.OutputHeight - info.OutputScanline
	if numLines > remaining {
		numLines = remaining
	}
	if numLines == 0 {
		return 0, nil
	}
	stride, err := checkedBufferLen(info.OutputWidth, info.OutputComponents)
	if err != nil {
		return 0, err
	}
	if stride <= 0 {
		return 0, nil
	}

	const maxBatchRows = 16
	batchRows := numLines
	if batchRows > maxBatchRows {
		batchRows = maxBatchRows
	}
	bufLen, err := checkedBufferLen(batchRows, stride)
	if err != nil {
		return 0, err
	}
	if err := dec.reserveMemory(int64(bufLen), "skip scanlines buffer"); err != nil {
		return 0, err
	}
	defer dec.mem.release(int64(bufLen))
	buf := make([]byte, bufLen)
	rows := make([][]byte, batchRows)
	for i := range rows {
		rows[i] = buf[i*stride : (i+1)*stride]
	}

	skipped := 0
	for skipped < numLines {
		if err := dec.checkContext(); err != nil {
			return skipped, err
		}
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

func (dec *Decoder) clearHeaderDefaults() {
	dec.headerParsed = false
	dec.defaultJPEGColorSpace = domain.CSUnknown
	dec.defaultOutColorSpace = domain.CSUnknown
	dec.defaultColorTransform = domain.CTNone
}

func (dec *Decoder) FinishDecompress() error {
	st := dec.p.State()
	if st == parserStateBufImage ||
		((st == parserStateScanning || st == parserStateRawOK) && dec.p.OutputScanline() >= dec.p.FrameInfo().OutputHeight) {
		// Release decode scratch buffers before scanning trailing markers to EOI
		// so trailing markers cannot coexist with large pixel planes in memory.
		dec.releaseDecodeBuffers()
		_ = dec.syncSavedMarkerBudget()
	}
	dec.tightenMarkerBudget()
	err := dec.p.FinishDecompress()
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, errSuspension) {
			dec.failDecompress()
			return nil
		}
		if dec.p.State() == parserStateStopping || dec.p.State() == parserStateStart {
			dec.failDecompress()
		}
		return err
	}
	dec.releaseDecodeBuffers()
	dec.clearHeaderDefaults()
	return nil
}

// ReleaseDecodeBuffers drops decoder-owned scratch buffers after callers finish reading output.
func (dec *Decoder) ReleaseDecodeBuffers() {
	if st := dec.p.State(); st == parserStateScanning || st == parserStateRawOK {
		dec.p.SetState(parserStateStopping)
	}
	dec.releaseDecodeBuffers()
}

func (dec *Decoder) releaseMCU() {
	if r, ok := dec.mcu.(releasableMCUDecoder); ok {
		r.Release()
	}
	dec.mcu = nil
	dec.fastMCU = nil
}

func (dec *Decoder) releaseDecodeBuffers() {
	dec.scan = scanLayout{}
	dec.releaseMCU()
	dec.releaseScanData()
	dec.idct = nil
	dec.flatIDCT = nil
	dec.outputBuf = [16]domain.BlockRow{}
	dec.blocks = nil
	dec.mcuDirty = 0
	dec.quantTables = nil
	dec.renderer = nil
	dec.windowRenderer = nil
	dec.componentBuf = nil
	dec.compFlat = nil
	dec.compStride = nil
	dec.planeHeights = nil
	dec.componentBufArr = [domain.MaxCompsInScan][][]byte{}
	dec.compFlatArr = [domain.MaxCompsInScan][]byte{}
	dec.compStrideArr = [domain.MaxCompsInScan]int{}
	dec.planeHeightsArr = [domain.MaxCompsInScan]int{}
	if dec.streamRowsPoolPtr != nil {
		rows := *dec.streamRowsPoolPtr
		clear(rows)
		if cap(rows) <= maxPooledStreamRows {
			*dec.streamRowsPoolPtr = rows[:0]
			streamRowsPool.Put(dec.streamRowsPoolPtr)
		}
		dec.streamRowsPoolPtr = nil
	}
	if dec.streamFlatPoolPtr != nil {
		flat := *dec.streamFlatPoolPtr
		if cap(flat) <= maxPooledStreamFlatBytes {
			*dec.streamFlatPoolPtr = flat[:0]
			streamFlatPool.Put(dec.streamFlatPoolPtr)
		}
		dec.streamFlatPoolPtr = nil
	}
	dec.streaming = false
	dec.streamLookahead = 0
	dec.streamRowsPerIMCU = 0
	dec.streamCurIMCU = 0
	dec.streamNextBoundary = 0
	dec.outputHeight = 0
	dec.rowGroupCtr = 0
	dec.rowGroupsAvail = 0
	dec.currentIMCURow = 0
	dec.totalIMCURows = 0
	dec.allDecoded = false
	dec.rawRowReserved = 0
	dec.memSavedCharged = 0
	dec.mem.reset()
	dec.restoreMarkerBudget()
}
