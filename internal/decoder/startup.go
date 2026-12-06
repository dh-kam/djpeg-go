package decoder

import (
	"fmt"

	"github.com/dh-kam/djpeg-go/internal/domain"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

func (dec *Decoder) ConsumeInput() (int, error) {
	return dec.d.ConsumeInput()
}

func (dec *Decoder) recordHeaderDefaults() {
	dec.headerParsed = true
	dec.defaultJPEGColorSpace = dec.d.JPEGColorSpace
	dec.defaultOutColorSpace = dec.d.OutColorSpace
	dec.defaultColorTransform = dec.d.ColorTransform
}

func (dec *Decoder) ReadHeader() (int, int, int, domain.ColorSpace, error) {
	retcode, err := dec.d.ReadHeader(true)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	if retcode != marker.JPEGHeaderOK {
		return 0, 0, 0, 0, ErrUnsupportedJPEG
	}
	dec.recordHeaderDefaults()
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	return dec.d.ImageWidth, dec.d.ImageHeight, dec.d.NumComponents, dec.d.JPEGColorSpace, nil
}

func (dec *Decoder) ReadHeaderStatus(requireImage bool) (int, error) {
	retcode, err := dec.d.ReadHeader(requireImage)
	if err != nil {
		return retcode, err
	}
	if retcode == marker.JPEGHeaderOK {
		dec.recordHeaderDefaults()
		dec.applyInputColorSpaceOverride()
		dec.applyOutputColorSpaceOverride()
		dec.applyColorTransformOverride()
	}
	return retcode, nil
}

func (dec *Decoder) StartDecompress() error {
	d := dec.d
	if d.GlobalState != marker.DStateReady {
		return marker.ErrBadState
	}
	if d.IsProgressive() || d.HasMultipleScans() {
		return dec.startMultiScanDecompress()
	}
	dec.mem.reset()
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	d.DoFancyUpsampling = dec.DoFancyUpsampling
	d.DisableChromaIDCTScaling = dec.DisableChromaIDCTScaling
	if err := dec.validateColorConversion(); err != nil {
		return err
	}
	if err := d.StartInputPass(); err != nil {
		return err
	}
	if err := dec.prepareScan(); err != nil {
		return err
	}
	if err := dec.buildQuantTables(); err != nil {
		return err
	}
	dec.buildIDCTTables()
	dec.blocks = make([]domain.Block, d.BlocksInMCU)

	if err := dec.readScanData(); err != nil {
		dec.releaseDecodeBuffers()
		return err
	}
	dec.mcu.Start(dec.scanData)
	if err := d.StartDecompress(); err != nil {
		dec.releaseDecodeBuffers()
		return err
	}
	if err := dec.setupColorPipeline(); err != nil {
		d.GlobalState = marker.DStateStart
		dec.releaseDecodeBuffers()
		return err
	}
	dec.totalIMCURows = d.MCURowsInScan
	dec.currentIMCURow = 0
	return nil
}

func (dec *Decoder) startMultiScanDecompress() error {
	d := dec.d
	dec.mem.reset()
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	d.DoFancyUpsampling = dec.DoFancyUpsampling
	d.DisableChromaIDCTScaling = dec.DisableChromaIDCTScaling
	if err := dec.validateColorConversion(); err != nil {
		return err
	}
	if d.NumComponents > len(d.CurCompInfo) {
		return fmt.Errorf("%w: multi-scan output with %d components", ErrUnsupportedJPEG, d.NumComponents)
	}

	coefficients, err := dec.readMultiScanCoefficients()
	if err != nil {
		dec.releaseDecodeBuffers()
		return err
	}
	marker.CalcOutputDimensions(d)
	dec.prepareFullImageScanGeometry()
	if err := dec.buildQuantTables(); err != nil {
		d.GlobalState = marker.DStateStart
		dec.releaseDecodeBuffers()
		return err
	}
	dec.buildIDCTTables()

	if err := d.StartDecompress(); err != nil {
		dec.releaseDecodeBuffers()
		return err
	}
	if err := dec.setupColorPipeline(); err != nil {
		d.GlobalState = marker.DStateStart
		dec.releaseDecodeBuffers()
		return err
	}
	if err := dec.renderCoefficientComponents(coefficients); err != nil {
		d.GlobalState = marker.DStateStart
		dec.releaseDecodeBuffers()
		return err
	}
	dec.totalIMCURows = d.TotalIMCURows
	dec.currentIMCURow = 0
	dec.allDecoded = true
	dec.rowGroupCtr = 0
	dec.rowGroupsAvail = d.OutputHeight
	return nil
}

func (dec *Decoder) validateColorConversion() error {
	d := dec.d
	if domain.ConversionSupported(d.NumComponents, d.JPEGColorSpace, d.OutColorSpace) {
		return nil
	}
	return fmt.Errorf("%w: unsupported %d-component conversion from %v to %v",
		ErrUnsupportedJPEG, d.NumComponents, d.JPEGColorSpace, d.OutColorSpace)
}

func (dec *Decoder) buildQuantTables() error {
	d := dec.d
	numComps := d.CompsInScan
	dec.quantTables = make([][domain.DCTSize2]int32, numComps)
	for ci := 0; ci < numComps; ci++ {
		comp := d.CurCompInfo[ci]
		if comp == nil {
			return marker.ErrNoQuantTable
		}
		qt := comp.QuantTable
		if qt == nil {
			if comp.QuantTblNo < 0 || comp.QuantTblNo >= domain.NumQuantTbls {
				return marker.ErrBadDQTIndex
			}
			qt = d.QuantTbls[comp.QuantTblNo]
		}
		if qt == nil {
			return marker.ErrNoQuantTable
		}
		for i := 0; i < domain.DCTSize2; i++ {
			dec.quantTables[ci][i] = int32(qt.QuantVal[i])
		}
	}
	return nil
}

func (dec *Decoder) buildIDCTTables() {
	dec.idct = dec.stages.NewTransformer(dec.idctMethod, dec.quantTables)
}

// prepareScan creates the entropy decoder for the scan the parser has reached.
func (dec *Decoder) prepareScan() error {
	mcu, err := dec.stages.NewMCUDecoder(dec.d)
	if err != nil {
		return err
	}
	dec.mcu = mcu
	return nil
}

func (dec *Decoder) setupColorPipeline() error {
	d := dec.d

	// Luma-only output does not need the chroma components; raw data output
	// needs every component.
	chromaNeeded := domain.ChromaNeeded(d.JPEGColorSpace, d.OutColorSpace)
	for ci := 0; ci < d.NumComponents; ci++ {
		if ci >= 1 && !chromaNeeded {
			d.CompInfo[ci].ComponentNeeded = false
		}
		if d.RawDataOut {
			d.CompInfo[ci].ComponentNeeded = true
		}
	}
	dec.renderer = dec.stages.NewRenderer(d, rendererOptions{
		fancyUpsampling:          dec.DoFancyUpsampling,
		disableChromaIDCTScaling: dec.DisableChromaIDCTScaling,
	})

	dec.componentBuf = make([][][]byte, d.NumComponents)
	for ci := 0; ci < d.NumComponents; ci++ {
		comp := &d.CompInfo[ci]
		if !comp.ComponentNeeded {
			continue
		}
		blockCols := d.MCUsPerRow * comp.MCUWidth
		if comp.WidthInBlocks > blockCols {
			blockCols = comp.WidthInBlocks
		}
		blockRows := d.TotalIMCURows * comp.VSampFactor
		if comp.HeightInBlocks > blockRows {
			blockRows = comp.HeightInBlocks
		}
		if d.MCURowsInScan*comp.MCUHeight > blockRows {
			blockRows = d.MCURowsInScan * comp.MCUHeight
		}
		rowWidth, err := checkedBufferLen(blockCols, comp.DCHScaledSize)
		if err != nil {
			return err
		}
		numRows, err := checkedBufferLen(blockRows, comp.DCVScaledSize)
		if err != nil {
			return err
		}
		flatLen, err := checkedBufferLen(numRows, rowWidth)
		if err != nil {
			return err
		}
		headerBytes, err := checkedBufferLen(numRows, 24)
		if err != nil {
			return err
		}
		if err := dec.reserveMemory(int64(flatLen)+int64(headerBytes), fmt.Sprintf("component %d buffer", ci)); err != nil {
			return err
		}
		flatBuf := make([]byte, flatLen)
		dec.componentBuf[ci] = make([][]byte, numRows)
		for r := 0; r < numRows; r++ {
			dec.componentBuf[ci][r] = flatBuf[r*rowWidth : (r+1)*rowWidth]
		}
	}

	dec.allDecoded = false
	dec.rowGroupCtr = d.MaxVSampFactor * d.MinDCTVScaledSize
	dec.rowGroupsAvail = d.MaxVSampFactor * d.MinDCTVScaledSize
	return nil
}
