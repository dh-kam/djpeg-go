package decoder

import (
	"github.com/dh-kam/djpeg-go/internal/domain"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

// ScanParameters describes the current SOS/per-scan decoder parameters.
type ScanParameters struct {
	ComponentsInScan    int
	MCUsPerRow          int
	MCURowsInScan       int
	BlocksInMCU         int
	SpectralStart       int
	SpectralEnd         int
	ApproxHigh          int
	ApproxLow           int
	LimitingSpectralEnd int
}

func (dec *Decoder) OutputWidth() int { return dec.d.OutputWidth }

func (dec *Decoder) OutputHeight() int { return dec.d.OutputHeight }

func (dec *Decoder) OutputComponents() int { return dec.d.OutputComponents }

func (dec *Decoder) OutputScanline() int { return dec.d.OutputScanline }

func (dec *Decoder) OutColorSpace() domain.ColorSpace { return dec.d.OutColorSpace }

func (dec *Decoder) JPEGColorSpace() domain.ColorSpace { return dec.d.JPEGColorSpace }

func (dec *Decoder) RawDataOut() bool { return dec.d.RawDataOut }

func (dec *Decoder) OutputGamma() float64 { return dec.d.OutputGamma }

func (dec *Decoder) DoBlockSmoothing() bool { return dec.d.DoBlockSmoothing }

func (dec *Decoder) ImageWidth() int { return dec.d.ImageWidth }

func (dec *Decoder) ImageHeight() int { return dec.d.ImageHeight }

func (dec *Decoder) NumComponents() int { return dec.d.NumComponents }

func (dec *Decoder) DataPrecision() int { return dec.d.DataPrecision }

func (dec *Decoder) MaxHSampFactor() int { return dec.d.MaxHSampFactor }

func (dec *Decoder) MaxVSampFactor() int { return dec.d.MaxVSampFactor }

func (dec *Decoder) MinDCTHScaledSize() int { return dec.d.MinDCTHScaledSize }

func (dec *Decoder) MinDCTVScaledSize() int { return dec.d.MinDCTVScaledSize }

func (dec *Decoder) BlockSize() int { return dec.d.BlockSize }

func (dec *Decoder) ScaleNum() uint { return dec.d.ScaleNum }

func (dec *Decoder) ScaleDenom() uint { return dec.d.ScaleDenom }

func (dec *Decoder) IsBaseline() bool { return dec.d.IsBaselineJPEG() }

func (dec *Decoder) IsProgressive() bool { return dec.d.IsProgressive() }

func (dec *Decoder) IsArithmetic() bool { return dec.d.ArithCodeFlag }

func (dec *Decoder) InputComplete() bool { return dec.d.InputComplete() }

func (dec *Decoder) HasMultipleScans() bool { return dec.d.HasMultipleScans() }

func (dec *Decoder) InputScanNumber() int { return dec.d.InputScanNumber }

func (dec *Decoder) OutputScanNumber() int { return dec.d.OutputScanNumber }

func (dec *Decoder) RecommendedOutputBufferHeight() int { return dec.d.RecOutbufHeight }

// RawDataLinesPerIMCURow returns the max_lines value required for one
// jpeg_read_raw_data call.
func (dec *Decoder) RawDataLinesPerIMCURow() int {
	return dec.d.MaxVSampFactor * dec.d.MinDCTVScaledSize
}

func (dec *Decoder) CalcOutputDimensions() {
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	dec.d.DoFancyUpsampling = dec.DoFancyUpsampling
	dec.d.DisableChromaIDCTScaling = dec.DisableChromaIDCTScaling
	marker.CalcOutputDimensions(dec.d)
}

func (dec *Decoder) JFIFInfo() (saw bool, major, minor, densityUnit uint8, xDensity, yDensity uint16) {
	return dec.d.SawJFIFMarker,
		dec.d.JFIFMajorVersion,
		dec.d.JFIFMinorVersion,
		dec.d.DensityUnit,
		dec.d.XDensity,
		dec.d.YDensity
}

func (dec *Decoder) AdobeInfo() (saw bool, transform uint8) {
	return dec.d.SawAdobeMarker, dec.d.AdobeTransform
}

func (dec *Decoder) RestartInterval() uint {
	return dec.d.RestartInterval
}

func (dec *Decoder) CCIR601Sampling() bool {
	return dec.d.CCIR601Sampling
}

func (dec *Decoder) ScanParameters() ScanParameters {
	return ScanParameters{
		ComponentsInScan:    dec.d.CompsInScan,
		MCUsPerRow:          dec.d.MCUsPerRow,
		MCURowsInScan:       dec.d.MCURowsInScan,
		BlocksInMCU:         dec.d.BlocksInMCU,
		SpectralStart:       dec.d.Ss,
		SpectralEnd:         dec.d.Se,
		ApproxHigh:          dec.d.Ah,
		ApproxLow:           dec.d.Al,
		LimitingSpectralEnd: dec.d.LimSe,
	}
}

func (dec *Decoder) ArithmeticConditioningTable(index int) (dcL, dcU, acK uint8, ok bool) {
	if index < 0 || index >= domain.NumArithTbls {
		return 0, 0, 0, false
	}
	return dec.d.ArithDCL[index], dec.d.ArithDCU[index], dec.d.ArithACK[index], true
}

func (dec *Decoder) ArithmeticConditioningTables() (dcL, dcU, acK [domain.NumArithTbls]uint8) {
	return dec.d.ArithDCL, dec.d.ArithDCU, dec.d.ArithACK
}

func (dec *Decoder) Components() []Component {
	out := make([]Component, 0, dec.d.NumComponents)
	for i := 0; i < dec.d.NumComponents; i++ {
		comp := dec.d.Component(i)
		if comp == nil {
			continue
		}
		out = append(out, Component{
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
		})
	}
	return out
}

func (dec *Decoder) QuantizationTable(index int) (values [64]uint16, sent bool, ok bool) {
	table := dec.d.GetQuantTable(index)
	if table == nil {
		return values, false, false
	}
	return table.QuantVal, table.SentTable, true
}

func (dec *Decoder) HuffmanTable(index int, dc bool) (bits [17]uint8, values [256]uint8, sent bool, ok bool) {
	table := dec.d.GetHuffTable(index, dc)
	if table == nil {
		return bits, values, false, false
	}
	return table.Bits, table.HuffVal, table.SentTable, true
}
