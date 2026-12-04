package decoder

import (
	"fmt"

	"github.com/dh-kam/djpeg-go/internal/domain"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

func (dec *Decoder) ConsumeInput() (int, error) {
	return dec.d.ConsumeInput()
}

func (dec *Decoder) ReadHeader() (int, int, int, domain.ColorSpace, error) {
	retcode, err := dec.d.ReadHeader(true)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	if retcode != marker.JPEGHeaderOK {
		return 0, 0, 0, 0, ErrUnsupportedJPEG
	}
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
		dec.applyInputColorSpaceOverride()
		dec.applyOutputColorSpaceOverride()
		dec.applyColorTransformOverride()
	}
	return retcode, nil
}

func (dec *Decoder) StartDecompress() error {
	d := dec.d
	if d.IsProgressive() {
		return dec.startProgressiveDecompress()
	}
	dec.mem.reset()
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	d.DoFancyUpsampling = dec.DoFancyUpsampling
	d.DisableChromaIDCTScaling = dec.DisableChromaIDCTScaling
	if err := d.StartInputPass(); err != nil {
		return err
	}
	if err := dec.prepareScan(); err != nil {
		return err
	}
	dec.buildQuantTables()
	dec.buildIDCTTables()
	dec.blocks = make([]domain.Block, d.BlocksInMCU)

	if err := dec.readAllScanData(); err != nil {
		return err
	}
	dec.mcu.Start(dec.scanData)
	if err := d.StartDecompress(); err != nil {
		return err
	}
	if err := dec.validateColorConversion(); err != nil {
		return err
	}
	if err := dec.setupColorPipeline(); err != nil {
		return err
	}
	dec.totalIMCURows = d.MCURowsInScan
	dec.currentIMCURow = 0
	return nil
}

func (dec *Decoder) startProgressiveDecompress() error {
	d := dec.d
	dec.mem.reset()
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	d.DoFancyUpsampling = dec.DoFancyUpsampling
	d.DisableChromaIDCTScaling = dec.DisableChromaIDCTScaling

	coefficients, err := dec.readProgressiveCoefficients()
	if err != nil {
		return err
	}
	if d.NumComponents > len(d.CurCompInfo) {
		return fmt.Errorf("%w: progressive output with %d components", ErrUnsupportedJPEG, d.NumComponents)
	}
	marker.CalcOutputDimensions(d)
	dec.prepareFullImageScanGeometry()
	dec.buildQuantTables()
	dec.buildIDCTTables()

	if err := d.StartDecompress(); err != nil {
		return err
	}
	if err := dec.validateColorConversion(); err != nil {
		return err
	}
	if err := dec.setupColorPipeline(); err != nil {
		return err
	}
	if err := dec.renderCoefficientComponents(coefficients); err != nil {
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

func (dec *Decoder) buildQuantTables() {
	d := dec.d
	numComps := d.CompsInScan
	dec.quantTables = make([][domain.DCTSize2]int32, numComps)
	for ci := 0; ci < numComps; ci++ {
		comp := d.CurCompInfo[ci]
		qt := d.QuantTbls[comp.QuantTblNo]
		if qt != nil {
			for i := 0; i < domain.DCTSize2; i++ {
				dec.quantTables[ci][i] = int32(qt.QuantVal[i])
			}
		}
	}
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
		rowWidth := d.MCUsPerRow * comp.MCUWidth * comp.DCHScaledSize
		numRows := d.TotalIMCURows * comp.MCUHeight * comp.DCVScaledSize
		flatLen, err := checkedBufferLen(numRows, rowWidth)
		if err != nil {
			return err
		}
		if err := dec.reserveMemory(int64(flatLen), fmt.Sprintf("component %d buffer", ci)); err != nil {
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
