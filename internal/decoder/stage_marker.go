package decoder

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/dh-kam/djpeg-go/internal/domain"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

const pooledReaderBufSize = 32 * 1024

var bufioReaderPool = sync.Pool{
	New: func() any {
		return bufio.NewReaderSize(nil, pooledReaderBufSize)
	},
}

// Sentinel errors forwarded from the marker adapter so the session core stays
// independent of internal/marker while preserving errors.Is matching.
var (
	errBadState   error = marker.ErrBadState
	errSuspension error = marker.ErrSuspension
)

// markerParser adapts *marker.Decompressor to the session's frameParser port.
type markerParser struct {
	d        *marker.Decompressor
	lenHint  int
	origSrc  io.Reader
	pooledBR *bufio.Reader
}

var _ frameParser = (*markerParser)(nil)

// markerDecompressorProvider lets stage_entropy access the underlying marker
// state without exposing internal/marker to the session core.
type markerDecompressorProvider interface {
	markerDecompressor() *marker.Decompressor
}

func newMarkerParser(r io.Reader) *markerParser {
	d := marker.NewDecompressor()
	m := &markerParser{d: d, origSrc: r}
	if r != nil {
		if lr, ok := r.(interface{ Len() int }); ok {
			if n := lr.Len(); n > 0 {
				m.lenHint = n
			}
		}
		if _, ok := r.(*bufio.Reader); !ok {
			br := bufioReaderPool.Get().(*bufio.Reader)
			br.Reset(r)
			m.pooledBR = br
			r = br
		}
	}
	d.SetSource(r)
	d.DoFancyUpsampling = true
	return m
}

func (m *markerParser) ensureBufferedReader() {
	if m.pooledBR != nil || m.origSrc == nil || m.d.Src != m.origSrc {
		return
	}
	if _, ok := m.origSrc.(*bufio.Reader); ok {
		return
	}
	br := bufioReaderPool.Get().(*bufio.Reader)
	br.Reset(m.origSrc)
	m.pooledBR = br
	m.d.SetSource(br)
}

func (m *markerParser) releasePooledReader(force bool) {
	if m.pooledBR == nil {
		return
	}
	if !force && m.pooledBR.Buffered() > 0 {
		return
	}
	br := m.pooledBR
	m.pooledBR = nil
	m.d.SetSource(m.origSrc)
	br.Reset(nil)
	bufioReaderPool.Put(br)
}

func (m *markerParser) markerDecompressor() *marker.Decompressor { return m.d }

func (m *markerParser) ReadHeader(requireImage bool) (int, error) {
	m.ensureBufferedReader()
	return m.d.ReadHeader(requireImage)
}

func (m *markerParser) ConsumeInput() (int, error) {
	m.ensureBufferedReader()
	return m.d.ConsumeInput()
}

func (m *markerParser) StartInputPass() error { return m.d.StartInputPass() }

func (m *markerParser) StartDecompress() error { return m.d.StartDecompress() }

func (m *markerParser) FinishDecompress() error {
	err := m.d.FinishDecompress()
	if err == nil {
		m.releasePooledReader(false)
	}
	return err
}

func (m *markerParser) ReadScanlines(scanlines [][]uint8) (int, error) {
	return m.d.ReadScanlines(scanlines)
}

func (m *markerParser) SetScanlineReader(fn func(scanlines [][]uint8) (int, error)) {
	if fn == nil {
		m.d.SetScanlineReader(nil)
		return
	}
	m.d.SetScanlineReader(func(_ *marker.Decompressor, scanlines [][]uint8) (int, error) {
		return fn(scanlines)
	})
}

func (m *markerParser) CalcOutputDimensions() { marker.CalcOutputDimensions(m.d) }

func (m *markerParser) Reset() { m.d.Reset() }

func (m *markerParser) Abort() {
	m.d.Abort()
	m.releasePooledReader(true)
}

func (m *markerParser) State() parserState {
	switch m.d.GlobalState {
	case marker.DStateStart:
		return parserStateStart
	case marker.DStateInHeader:
		return parserStateInHeader
	case marker.DStateReady:
		return parserStateReady
	case marker.DStatePreload:
		return parserStatePreload
	case marker.DStatePreScan:
		return parserStatePreScan
	case marker.DStateScanning:
		return parserStateScanning
	case marker.DStateRawOK:
		return parserStateRawOK
	case marker.DStateBufImage:
		return parserStateBufImage
	case marker.DStateBufPost:
		return parserStateBufPost
	case marker.DStateStopping:
		return parserStateStopping
	default:
		return parserStateStart
	}
}

func (m *markerParser) SetState(state parserState) {
	switch state {
	case parserStateStart:
		m.d.GlobalState = marker.DStateStart
	case parserStateInHeader:
		m.d.GlobalState = marker.DStateInHeader
	case parserStateReady:
		m.d.GlobalState = marker.DStateReady
	case parserStatePreload:
		m.d.GlobalState = marker.DStatePreload
	case parserStatePreScan:
		m.d.GlobalState = marker.DStatePreScan
	case parserStateScanning:
		m.d.GlobalState = marker.DStateScanning
	case parserStateRawOK:
		m.d.GlobalState = marker.DStateRawOK
	case parserStateBufImage:
		m.d.GlobalState = marker.DStateBufImage
	case parserStateBufPost:
		m.d.GlobalState = marker.DStateBufPost
	case parserStateStopping:
		m.d.GlobalState = marker.DStateStopping
	}
}

func (m *markerParser) Source() io.Reader { return m.d.Src }

func (m *markerParser) SourceLenHint() int { return m.lenHint }

func (m *markerParser) UnreadMarker() int { return m.d.UnreadMarker }

func (m *markerParser) SetUnreadMarker(code int) { m.d.UnreadMarker = code }

func (m *markerParser) FrameInfo() frameInfo {
	d := m.d
	return frameInfo{
		ImageWidth:        d.ImageWidth,
		ImageHeight:       d.ImageHeight,
		OutputWidth:       d.OutputWidth,
		OutputHeight:      d.OutputHeight,
		NumComponents:     d.NumComponents,
		OutputComponents:  d.OutputComponents,
		DataPrecision:     d.DataPrecision,
		MaxHSampFactor:    d.MaxHSampFactor,
		MaxVSampFactor:    d.MaxVSampFactor,
		MinDCTHScaledSize: d.MinDCTHScaledSize,
		MinDCTVScaledSize: d.MinDCTVScaledSize,
		BlockSize:         d.BlockSize,
		TotalIMCURows:     d.TotalIMCURows,
		ScaleNum:          d.ScaleNum,
		ScaleDenom:        d.ScaleDenom,
		JPEGColorSpace:    d.JPEGColorSpace,
		OutColorSpace:     d.OutColorSpace,
		ColorTransform:    d.ColorTransform,
		RawDataOut:        d.RawDataOut,
		OutputGamma:       d.OutputGamma,
		DoBlockSmoothing:  d.DoBlockSmoothing,
		CCIR601Sampling:   d.CCIR601Sampling,
		RestartInterval:   d.RestartInterval,
		Baseline:          d.IsBaselineJPEG(),
		Progressive:       d.IsProgressive(),
		Arithmetic:        d.ArithCodeFlag,
		HasMultipleScans:  d.HasMultipleScans(),
		InputComplete:     d.InputComplete(),
		InputScanNumber:   d.InputScanNumber,
		OutputScanNumber:  d.OutputScanNumber,
		RecOutbufHeight:   d.RecOutbufHeight,
		OutputScanline:    d.OutputScanline,
	}
}

func (m *markerParser) ScanLayout() scanLayout {
	d := m.d
	sl := scanLayout{
		CompsInScan:   d.CompsInScan,
		MCUsPerRow:    d.MCUsPerRow,
		MCURowsInScan: d.MCURowsInScan,
		BlocksInMCU:   d.BlocksInMCU,
		Ss:            d.Ss,
		Se:            d.Se,
		Ah:            d.Ah,
		Al:            d.Al,
		LimSe:         d.LimSe,
	}
	for ci := 0; ci < d.CompsInScan && ci < len(d.CurCompInfo); ci++ {
		comp := d.CurCompInfo[ci]
		if comp == nil {
			sl.Comps[ci].ComponentIndex = -1
			continue
		}
		sl.Comps[ci] = scanComponent{
			Valid:           true,
			ComponentIndex:  comp.ComponentIndex,
			ComponentNeeded: comp.ComponentNeeded,
			HSampFactor:     comp.HSampFactor,
			VSampFactor:     comp.VSampFactor,
			DCHScaledSize:   comp.DCHScaledSize,
			DCVScaledSize:   comp.DCVScaledSize,
			MCUWidth:        comp.MCUWidth,
			MCUHeight:       comp.MCUHeight,
			MCUBlocks:       comp.MCUBlocks,
			MCUSampleWidth:  comp.MCUSampleWidth,
			LastColWidth:    comp.LastColWidth,
			LastRowHeight:   comp.LastRowHeight,
		}
	}
	return sl
}

func componentFromMarker(comp *marker.ComponentInfo) Component {
	return Component{
		ID:                     comp.ComponentID,
		Index:                  comp.ComponentIndex,
		HSampFactor:            comp.HSampFactor,
		VSampFactor:            comp.VSampFactor,
		QuantizationTableIndex: comp.QuantTblNo,
		DCHuffmanTableIndex:    comp.DCTblNo,
		ACHuffmanTableIndex:    comp.ACTblNo,
		WidthInBlocks:          comp.WidthInBlocks,
		HeightInBlocks:         comp.HeightInBlocks,
		DownsampledWidth:       comp.DownsampledWidth,
		DownsampledHeight:      comp.DownsampledHeight,
		DCTHScaledSize:         comp.DCHScaledSize,
		DCTVScaledSize:         comp.DCVScaledSize,
		ComponentNeeded:        comp.ComponentNeeded,
	}
}

func (m *markerParser) Components() []Component {
	out := make([]Component, 0, m.d.NumComponents)
	for i := 0; i < m.d.NumComponents; i++ {
		comp := m.d.Component(i)
		if comp == nil {
			continue
		}
		out = append(out, componentFromMarker(comp))
	}
	return out
}

func (m *markerParser) Component(index int) (Component, bool) {
	comp := m.d.Component(index)
	if comp == nil {
		return Component{}, false
	}
	return componentFromMarker(comp), true
}

func (m *markerParser) SetComponentNeeded(index int, needed bool) {
	if comp := m.d.Component(index); comp != nil {
		comp.ComponentNeeded = needed
	}
}

func (m *markerParser) PrepareFullImageScanGeometry() error {
	d := m.d
	if d.NumComponents > len(d.CurCompInfo) {
		return fmt.Errorf("%w: multi-scan output with %d components", ErrUnsupportedJPEG, d.NumComponents)
	}
	d.CompsInScan = d.NumComponents
	d.MCUsPerRow = domain.JDivRoundUp(d.ImageWidth, d.MaxHSampFactor*d.BlockSize)
	d.MCURowsInScan = d.TotalIMCURows
	d.BlocksInMCU = 0
	for ci := 0; ci < d.NumComponents; ci++ {
		comp := &d.CompInfo[ci]
		if ci < len(d.CurCompInfo) {
			d.CurCompInfo[ci] = comp
		}
		comp.MCUWidth = comp.HSampFactor
		comp.MCUHeight = comp.VSampFactor
		comp.MCUBlocks = comp.MCUWidth * comp.MCUHeight
		comp.MCUSampleWidth = comp.MCUWidth * comp.DCHScaledSize
		tmp := comp.WidthInBlocks % comp.MCUWidth
		if tmp == 0 {
			tmp = comp.MCUWidth
		}
		comp.LastColWidth = tmp
		tmp = comp.HeightInBlocks % comp.MCUHeight
		if tmp == 0 {
			tmp = comp.MCUHeight
		}
		comp.LastRowHeight = tmp
		for block := 0; block < comp.MCUBlocks && d.BlocksInMCU < len(d.MCUMembership); block++ {
			d.MCUMembership[d.BlocksInMCU] = ci
			d.BlocksInMCU++
		}
	}
	return nil
}

func (m *markerParser) ScanQuantTables() ([][domain.DCTSize2]int32, error) {
	d := m.d
	numComps := d.CompsInScan
	tables := make([][domain.DCTSize2]int32, numComps)
	for ci := 0; ci < numComps; ci++ {
		comp := d.CurCompInfo[ci]
		if comp == nil {
			return nil, marker.ErrNoQuantTable
		}
		qt := comp.QuantTable
		if qt == nil {
			if comp.QuantTblNo < 0 || comp.QuantTblNo >= domain.NumQuantTbls {
				return nil, marker.ErrBadDQTIndex
			}
			qt = d.QuantTbls[comp.QuantTblNo]
		}
		if qt == nil {
			return nil, marker.ErrNoQuantTable
		}
		for i := 0; i < domain.DCTSize2; i++ {
			tables[ci][i] = int32(qt.QuantVal[i])
		}
	}
	return tables, nil
}

func (m *markerParser) OutputScanline() int { return m.d.OutputScanline }

func (m *markerParser) SetOutputScanline(row int) { m.d.OutputScanline = row }

func (m *markerParser) AdvanceOutputScanline(delta int) { m.d.OutputScanline += delta }

func (m *markerParser) SetDoFancyUpsampling(enabled bool) { m.d.DoFancyUpsampling = enabled }

func (m *markerParser) SetDisableChromaIDCTScaling(disabled bool) {
	m.d.DisableChromaIDCTScaling = disabled
}

func (m *markerParser) SetRawDataOut(enabled bool) { m.d.RawDataOut = enabled }

func (m *markerParser) SetScale(numerator, denominator uint) {
	m.d.ScaleNum = numerator
	m.d.ScaleDenom = denominator
}

func (m *markerParser) SetOutputGamma(gamma float64) { m.d.OutputGamma = gamma }

func (m *markerParser) SetBlockSmoothing(enabled bool) { m.d.DoBlockSmoothing = enabled }

func (m *markerParser) SetJPEGColorSpace(cs domain.ColorSpace) { m.d.JPEGColorSpace = cs }

func (m *markerParser) SetOutColorSpace(cs domain.ColorSpace) { m.d.OutColorSpace = cs }

func (m *markerParser) SetColorTransform(ct domain.ColorTransform) { m.d.ColorTransform = ct }

func (m *markerParser) SetMaxMarkerBytes(limit int64) { m.d.MaxMarkerBytes = limit }

func (m *markerParser) SetContext(ctx context.Context) { m.d.SetContext(ctx) }

func (m *markerParser) SaveMarkers(markerCode int, lengthLimit uint) error {
	if markerCode != marker.M_COM && (markerCode < marker.M_APP0 || markerCode > marker.M_APP15) {
		return errors.New("jpeg: unsupported marker save code")
	}
	m.d.SaveMarkers(markerCode, lengthLimit)
	return nil
}

func (m *markerParser) SetMarkerProcessor(markerCode int, processor func(SavedMarker) error) error {
	if markerCode != marker.M_COM && (markerCode < marker.M_APP0 || markerCode > marker.M_APP15) {
		return errors.New("jpeg: unsupported marker processor code")
	}
	if processor == nil {
		return errors.New("jpeg: nil marker processor")
	}
	m.d.SetMarkerDataProcessor(markerCode, func(code int, originalLength uint, data []byte) error {
		// processMarkerData already allocates a fresh slice per marker payload.
		return processor(SavedMarker{
			Code:           code,
			OriginalLength: originalLength,
			Data:           data,
		})
	})
	return nil
}

func (m *markerParser) SavedBytes() int64 {
	return m.d.SavedBytes()
}

func (m *markerParser) SavedMarkers() []SavedMarker {
	var out []SavedMarker
	for cur := m.d.MarkerList; cur != nil; cur = cur.Next {
		data := make([]byte, len(cur.Data))
		copy(data, cur.Data)
		out = append(out, SavedMarker{
			Code:           int(cur.Marker),
			OriginalLength: cur.OriginalLength,
			Data:           data,
		})
	}
	return out
}

func (m *markerParser) JFIFInfo() (saw bool, major, minor, densityUnit uint8, xDensity, yDensity uint16) {
	return m.d.SawJFIFMarker,
		m.d.JFIFMajorVersion,
		m.d.JFIFMinorVersion,
		m.d.DensityUnit,
		m.d.XDensity,
		m.d.YDensity
}

func (m *markerParser) AdobeInfo() (saw bool, transform uint8) {
	return m.d.SawAdobeMarker, m.d.AdobeTransform
}

func (m *markerParser) ArithmeticConditioningTable(index int) (dcL, dcU, acK uint8, ok bool) {
	if index < 0 || index >= domain.NumArithTbls {
		return 0, 0, 0, false
	}
	return m.d.ArithDCL[index], m.d.ArithDCU[index], m.d.ArithACK[index], true
}

func (m *markerParser) ArithmeticConditioningTables() (dcL, dcU, acK [domain.NumArithTbls]uint8) {
	return m.d.ArithDCL, m.d.ArithDCU, m.d.ArithACK
}

func (m *markerParser) QuantizationTable(index int) (values [64]uint16, sent bool, ok bool) {
	table := m.d.GetQuantTable(index)
	if table == nil {
		return values, false, false
	}
	return table.QuantVal, table.SentTable, true
}

func (m *markerParser) HuffmanTable(index int, dc bool) (bits [17]uint8, values [256]uint8, sent bool, ok bool) {
	table := m.d.GetHuffTable(index, dc)
	if table == nil {
		return bits, values, false, false
	}
	return table.Bits, table.HuffVal, table.SentTable, true
}
