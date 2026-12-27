package decoder

import (
	"fmt"
	"sync"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

const (
	maxPooledStreamFlatBytes = 1 << 20
	maxPooledStreamRows      = 256
)

var (
	streamFlatPool = sync.Pool{
		New: func() any {
			b := make([]byte, 0, 64*1024)
			return &b
		},
	}
	streamRowsPool = sync.Pool{
		New: func() any {
			r := make([][]byte, 0, 128)
			return &r
		},
	}
)

func (dec *Decoder) ConsumeInput() (int, error) {
	if err := dec.checkContext(); err != nil {
		return parserSuspended, err
	}
	retcode, err := dec.p.ConsumeInput()
	if err == nil && retcode == parserReachedSOS && !dec.headerParsed {
		dec.recordHeaderDefaults()
		dec.applyInputColorSpaceOverride()
		dec.applyOutputColorSpaceOverride()
		dec.applyColorTransformOverride()
	}
	return retcode, err
}

func (dec *Decoder) recordHeaderDefaults() {
	info := dec.p.FrameInfo()
	dec.headerParsed = true
	dec.defaultJPEGColorSpace = info.JPEGColorSpace
	dec.defaultOutColorSpace = info.OutColorSpace
	dec.defaultColorTransform = info.ColorTransform
}

func (dec *Decoder) ReadHeader() (int, int, int, domain.ColorSpace, error) {
	if err := dec.checkContext(); err != nil {
		return 0, 0, 0, 0, err
	}
	retcode, err := dec.p.ReadHeader(true)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	if retcode != parserHeaderOK {
		return 0, 0, 0, 0, ErrUnsupportedJPEG
	}
	dec.recordHeaderDefaults()
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	info := dec.p.FrameInfo()
	return info.ImageWidth, info.ImageHeight, info.NumComponents, info.JPEGColorSpace, nil
}

func (dec *Decoder) ReadHeaderStatus(requireImage bool) (int, error) {
	if err := dec.checkContext(); err != nil {
		return parserSuspended, err
	}
	retcode, err := dec.p.ReadHeader(requireImage)
	if err != nil {
		return retcode, err
	}
	if retcode == parserHeaderOK {
		dec.recordHeaderDefaults()
		dec.applyInputColorSpaceOverride()
		dec.applyOutputColorSpaceOverride()
		dec.applyColorTransformOverride()
	}
	return retcode, nil
}

func (dec *Decoder) StartDecompress() error {
	if err := dec.checkContext(); err != nil {
		return err
	}
	if dec.p.State() != parserStateReady {
		return errBadState
	}
	info := dec.p.FrameInfo()
	if info.Progressive || info.HasMultipleScans {
		return dec.startMultiScanDecompress()
	}
	if err := dec.resetBudgetForDecode(); err != nil {
		return err
	}
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	dec.p.SetDoFancyUpsampling(dec.DoFancyUpsampling)
	dec.p.SetDisableChromaIDCTScaling(dec.DisableChromaIDCTScaling)
	if err := dec.validateColorConversion(); err != nil {
		return err
	}
	if err := dec.p.StartInputPass(); err != nil {
		return err
	}
	if err := dec.prepareScan(); err != nil {
		return err
	}
	if err := dec.buildQuantTables(); err != nil {
		return err
	}
	dec.buildIDCTTables()
	dec.mcuDirty = 0
	if dec.scan.BlocksInMCU <= len(dec.blocksBuf) {
		dec.blocksBuf = [domain.MaxBlocksInMCU]domain.Block{}
		dec.blocks = dec.blocksBuf[:dec.scan.BlocksInMCU]
	} else {
		dec.blocks = make([]domain.Block, dec.scan.BlocksInMCU)
	}

	if err := dec.readScanData(); err != nil {
		dec.failDecompress()
		return err
	}
	dec.mcu.Start(dec.scanData)
	if err := dec.p.StartDecompress(); err != nil {
		dec.failDecompress()
		return err
	}
	if err := dec.setupColorPipeline(); err != nil {
		dec.failDecompress()
		return err
	}
	dec.scan = dec.p.ScanLayout()
	dec.totalIMCURows = dec.scan.MCURowsInScan
	dec.currentIMCURow = 0
	return nil
}

func (dec *Decoder) startMultiScanDecompress() error {
	if err := dec.resetBudgetForDecode(); err != nil {
		return err
	}
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	dec.p.SetDoFancyUpsampling(dec.DoFancyUpsampling)
	dec.p.SetDisableChromaIDCTScaling(dec.DisableChromaIDCTScaling)
	if err := dec.validateColorConversion(); err != nil {
		return err
	}
	if dec.p.FrameInfo().NumComponents > domain.MaxCompsInScan {
		return fmt.Errorf("%w: multi-scan output with %d components", ErrUnsupportedJPEG, dec.p.FrameInfo().NumComponents)
	}

	coefficients, coeffBytes, err := dec.readMultiScanCoefficients()
	if err != nil {
		dec.failDecompress()
		return err
	}
	dec.p.CalcOutputDimensions()
	if err := dec.p.PrepareFullImageScanGeometry(); err != nil {
		dec.failDecompress()
		return err
	}
	dec.scan = dec.p.ScanLayout()
	if err := dec.buildQuantTables(); err != nil {
		dec.failDecompress()
		return err
	}
	dec.buildIDCTTables()

	if err := dec.p.StartDecompress(); err != nil {
		dec.failDecompress()
		return err
	}
	if err := dec.setupColorPipeline(); err != nil {
		dec.failDecompress()
		return err
	}
	dec.scan = dec.p.ScanLayout()
	if err := dec.renderCoefficientComponents(coefficients); err != nil {
		dec.failDecompress()
		return err
	}
	// Release transient coefficient arrays now that component planes are populated.
	coefficients = nil
	dec.mem.release(coeffBytes)
	info := dec.p.FrameInfo()
	dec.totalIMCURows = info.TotalIMCURows
	dec.currentIMCURow = 0
	dec.allDecoded = true
	dec.rowGroupCtr = 0
	dec.rowGroupsAvail = info.OutputHeight
	return nil
}

func (dec *Decoder) validateColorConversion() error {
	info := dec.p.FrameInfo()
	if domain.ConversionSupported(info.NumComponents, info.JPEGColorSpace, info.OutColorSpace) {
		return nil
	}
	return fmt.Errorf("%w: unsupported %d-component conversion from %v to %v",
		ErrUnsupportedJPEG, info.NumComponents, info.JPEGColorSpace, info.OutColorSpace)
}

func (dec *Decoder) buildQuantTables() error {
	tables, err := dec.p.ScanQuantTables()
	if err != nil {
		return err
	}
	dec.quantTables = tables
	return nil
}

func (dec *Decoder) buildIDCTTables() {
	dec.idct = dec.stages.NewTransformer(dec.idctMethod, dec.quantTables)
	dec.flatIDCT, _ = dec.idct.(flatBlockTransformer)
}

// prepareScan creates the entropy decoder for the scan the parser has reached.
func (dec *Decoder) prepareScan() error {
	dec.releaseMCU()
	dec.scan = dec.p.ScanLayout()
	mcu, err := dec.stages.NewMCUDecoder(dec.p)
	if err != nil {
		return err
	}
	dec.mcu = mcu
	if fm, ok := mcu.(fastSequentialMCUDecoder); ok && fm.CanFastSequential() {
		dec.fastMCU = fm
	} else {
		dec.fastMCU = nil
	}
	return nil
}

func (dec *Decoder) setupColorPipeline() error {
	info := dec.p.FrameInfo()

	// Luma-only output does not need the chroma components; raw data output
	// needs every component.
	chromaNeeded := domain.ChromaNeeded(info.JPEGColorSpace, info.OutColorSpace)
	for ci := 0; ci < info.NumComponents; ci++ {
		if ci >= 1 && !chromaNeeded {
			dec.p.SetComponentNeeded(ci, false)
		}
		if info.RawDataOut {
			dec.p.SetComponentNeeded(ci, true)
		}
	}
	dec.renderer = dec.stages.NewRenderer(dec.p, rendererOptions{
		fancyUpsampling:          dec.DoFancyUpsampling,
		disableChromaIDCTScaling: dec.DisableChromaIDCTScaling,
	})
	dec.windowRenderer, _ = dec.renderer.(windowedRowRenderer)
	if se, ok := dec.renderer.(scratchEstimator); ok {
		if scratchBytes := se.ScratchBytes(); scratchBytes > 0 {
			if err := dec.reserveMemory(scratchBytes, "renderer scratch"); err != nil {
				return err
			}
		}
	}

	scan := dec.p.ScanLayout()
	comps := dec.p.Components()

	dec.streaming = false
	dec.streamLookahead = 0
	dec.streamRowsPerIMCU = 0
	dec.streamCurIMCU = 0
	dec.streamNextBoundary = 0
	dec.planeHeights = nil

	ringSlots := 0
	if !info.Progressive && !info.HasMultipleScans && !info.RawDataOut && dec.windowRenderer != nil {
		if rowsPerScanRow, lookahead, slots, ok := dec.planSequentialStreaming(info, scan, comps); ok {
			dec.streaming = true
			dec.streamRowsPerIMCU = rowsPerScanRow
			dec.streamNextBoundary = rowsPerScanRow
			dec.streamLookahead = lookahead
			ringSlots = slots
			if info.NumComponents <= len(dec.planeHeightsArr) {
				clear(dec.planeHeightsArr[:info.NumComponents])
				dec.planeHeights = dec.planeHeightsArr[:info.NumComponents]
			} else {
				dec.planeHeights = make([]int, info.NumComponents)
			}
		}
	}

	if info.NumComponents <= len(dec.componentBufArr) {
		clear(dec.componentBufArr[:info.NumComponents])
		clear(dec.compFlatArr[:info.NumComponents])
		clear(dec.compStrideArr[:info.NumComponents])
		dec.componentBuf = dec.componentBufArr[:info.NumComponents]
		dec.compFlat = dec.compFlatArr[:info.NumComponents]
		dec.compStride = dec.compStrideArr[:info.NumComponents]
	} else {
		dec.componentBuf = make([][][]byte, info.NumComponents)
		dec.compFlat = make([][]byte, info.NumComponents)
		dec.compStride = make([]int, info.NumComponents)
	}

	type compAllocSpec struct {
		allocRows int
		rowWidth  int
		flatLen   int
		needed    bool
	}
	var specsBuf [domain.MaxComponents]compAllocSpec
	var specs []compAllocSpec
	if info.NumComponents <= len(specsBuf) {
		specs = specsBuf[:info.NumComponents]
	} else {
		specs = make([]compAllocSpec, info.NumComponents)
	}

	maxInt := int(^uint(0) >> 1)
	totalFlat := 0
	totalRows := 0
	for ci := 0; ci < info.NumComponents && ci < len(comps); ci++ {
		comp := comps[ci]
		if !comp.ComponentNeeded {
			continue
		}
		mcuWidth, mcuHeight := comp.HSampFactor, comp.VSampFactor
		for s := 0; s < scan.CompsInScan; s++ {
			if scan.Comps[s].Valid && scan.Comps[s].ComponentIndex == ci {
				mcuWidth = scan.Comps[s].MCUWidth
				mcuHeight = scan.Comps[s].MCUHeight
				break
			}
		}
		blockCols := scan.MCUsPerRow * mcuWidth
		if comp.WidthInBlocks > blockCols {
			blockCols = comp.WidthInBlocks
		}
		blockRows := info.TotalIMCURows * comp.VSampFactor
		if comp.HeightInBlocks > blockRows {
			blockRows = comp.HeightInBlocks
		}
		if scan.MCURowsInScan*mcuHeight > blockRows {
			blockRows = scan.MCURowsInScan * mcuHeight
		}
		rowWidth, err := checkedBufferLen(blockCols, comp.DCTHScaledSize)
		if err != nil {
			return err
		}
		logicalRows, err := checkedBufferLen(blockRows, comp.DCTVScaledSize)
		if err != nil {
			return err
		}
		allocRows := logicalRows
		if dec.streaming {
			stepRows, err := checkedBufferLen(mcuHeight, comp.DCTVScaledSize)
			if err != nil {
				return err
			}
			decodedRows, err := checkedBufferLen(scan.MCURowsInScan, stepRows)
			if err != nil {
				return err
			}
			dec.planeHeights[ci] = decodedRows
			compSlots := ringSlots
			if dec.streamLookahead > 0 {
				if stepRows == dec.streamRowsPerIMCU {
					compSlots = 2
				} else {
					compSlots = 4
				}
				if scan.MCURowsInScan < compSlots {
					compSlots = scan.MCURowsInScan
				}
			}
			ringRows, err := checkedBufferLen(compSlots, stepRows)
			if err != nil {
				return err
			}
			if ringRows < allocRows {
				allocRows = ringRows
			}
		}
		flatLen, err := checkedBufferLen(allocRows, rowWidth)
		if err != nil {
			return err
		}
		headerBytes, err := checkedBufferLen(allocRows, 24)
		if err != nil {
			return err
		}
		needBytes := int64(flatLen) + int64(headerBytes)
		if dec.mem.limit > 0 && needBytes > dec.mem.limit-dec.mem.used {
			return dec.reserveMemory(needBytes, fmt.Sprintf("component %d buffer", ci))
		}
		dec.mem.used += needBytes
		if flatLen > maxInt-totalFlat || allocRows > maxInt-totalRows {
			return fmt.Errorf("%w: total component buffer too large", ErrMemoryLimitExceeded)
		}
		totalFlat += flatLen
		totalRows += allocRows
		specs[ci] = compAllocSpec{
			allocRows: allocRows,
			rowWidth:  rowWidth,
			flatLen:   flatLen,
			needed:    true,
		}
	}

	var allFlat []byte
	var allRows [][]byte
	if totalFlat > 0 {
		if dec.streaming && dec.mem.limit == 0 && totalFlat <= maxPooledStreamFlatBytes {
			fp := streamFlatPool.Get().(*[]byte)
			if cap(*fp) < totalFlat {
				*fp = make([]byte, totalFlat)
			} else {
				*fp = (*fp)[:totalFlat]
				clear(*fp)
			}
			allFlat = *fp
			dec.streamFlatPoolPtr = fp
		} else {
			allFlat = make([]byte, totalFlat)
		}
	}
	if totalRows > 0 {
		if dec.streaming && dec.mem.limit == 0 && totalRows <= maxPooledStreamRows {
			rp := streamRowsPool.Get().(*[][]byte)
			if cap(*rp) < totalRows {
				*rp = make([][]byte, totalRows)
			} else {
				*rp = (*rp)[:totalRows]
			}
			allRows = *rp
			dec.streamRowsPoolPtr = rp
		} else {
			allRows = make([][]byte, totalRows)
		}
	}

	flatOff := 0
	rowOff := 0
	for ci := 0; ci < info.NumComponents && ci < len(comps); ci++ {
		sp := specs[ci]
		if !sp.needed {
			continue
		}
		flatBuf := allFlat[flatOff : flatOff+sp.flatLen : flatOff+sp.flatLen]
		flatOff += sp.flatLen
		rowsSlice := allRows[rowOff : rowOff+sp.allocRows : rowOff+sp.allocRows]
		rowOff += sp.allocRows
		dec.compFlat[ci] = flatBuf
		dec.compStride[ci] = sp.rowWidth
		dec.componentBuf[ci] = rowsSlice
		for r := 0; r < sp.allocRows; r++ {
			rowsSlice[r] = flatBuf[r*sp.rowWidth : (r+1)*sp.rowWidth]
		}
	}

	dec.allDecoded = false
	dec.outputHeight = info.OutputHeight
	dec.rowGroupCtr = info.MaxVSampFactor * info.MinDCTVScaledSize
	dec.rowGroupsAvail = info.MaxVSampFactor * info.MinDCTVScaledSize
	return nil
}

// planSequentialStreaming checks whether a single-scan sequential decode can
// stream iMCU rows through a compact ring buffer instead of allocating full
// component planes.
func (dec *Decoder) planSequentialStreaming(info frameInfo, scan scanLayout, comps []Component) (rowsPerScanRow, lookahead, ringSlots int, ok bool) {
	if scan.CompsInScan != info.NumComponents || scan.CompsInScan <= 0 || scan.MCURowsInScan <= 0 || len(comps) < info.NumComponents {
		return 0, 0, 0, false
	}
	if info.MaxVSampFactor <= 0 || info.MinDCTVScaledSize <= 0 {
		return 0, 0, 0, false
	}
	fullV := info.MaxVSampFactor * info.MinDCTVScaledSize
	var seen [domain.MaxCompsInScan]bool
	for s := 0; s < scan.CompsInScan; s++ {
		sc := &scan.Comps[s]
		if !sc.Valid || sc.ComponentIndex < 0 || sc.ComponentIndex >= info.NumComponents || seen[sc.ComponentIndex] {
			return 0, 0, 0, false
		}
		seen[sc.ComponentIndex] = true
		if sc.MCUHeight <= 0 || sc.DCVScaledSize <= 0 {
			return 0, 0, 0, false
		}
		if scan.CompsInScan > 1 && sc.MCUHeight != sc.VSampFactor {
			return 0, 0, 0, false
		}
	}
	if scan.CompsInScan == 1 {
		rowsPerScanRow = scan.Comps[0].MCUHeight * scan.Comps[0].DCVScaledSize
		if rowsPerScanRow <= 0 {
			return 0, 0, 0, false
		}
		return rowsPerScanRow, 0, 1, true
	}

	rowsPerScanRow = fullV
	needsLookahead := false
	if dec.DoFancyUpsampling {
		for ci := 0; ci < info.NumComponents; ci++ {
			comp := comps[ci]
			if !comp.ComponentNeeded {
				continue
			}
			compV := comp.VSampFactor * comp.DCTVScaledSize
			if compV > 0 && fullV%compV == 0 && fullV/compV == 2 {
				needsLookahead = true
				break
			}
		}
	}
	if needsLookahead {
		lookahead = 1
		ringSlots = 3
		if scan.MCURowsInScan < ringSlots {
			ringSlots = scan.MCURowsInScan
		}
	} else {
		lookahead = 0
		ringSlots = 1
	}
	return rowsPerScanRow, lookahead, ringSlots, true
}
