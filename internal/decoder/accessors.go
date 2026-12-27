package decoder

import "github.com/dh-kam/djpeg-go/internal/domain"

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

func (dec *Decoder) OutputWidth() int { return dec.p.FrameInfo().OutputWidth }

func (dec *Decoder) OutputHeight() int { return dec.p.FrameInfo().OutputHeight }

func (dec *Decoder) OutputComponents() int { return dec.p.FrameInfo().OutputComponents }

func (dec *Decoder) OutputScanline() int { return dec.p.OutputScanline() }

func (dec *Decoder) OutColorSpace() domain.ColorSpace { return dec.p.FrameInfo().OutColorSpace }

func (dec *Decoder) JPEGColorSpace() domain.ColorSpace { return dec.p.FrameInfo().JPEGColorSpace }

func (dec *Decoder) RawDataOut() bool { return dec.p.FrameInfo().RawDataOut }

func (dec *Decoder) OutputGamma() float64 { return dec.p.FrameInfo().OutputGamma }

func (dec *Decoder) DoBlockSmoothing() bool { return dec.p.FrameInfo().DoBlockSmoothing }

func (dec *Decoder) ImageWidth() int { return dec.p.FrameInfo().ImageWidth }

func (dec *Decoder) ImageHeight() int { return dec.p.FrameInfo().ImageHeight }

func (dec *Decoder) NumComponents() int { return dec.p.FrameInfo().NumComponents }

func (dec *Decoder) DataPrecision() int { return dec.p.FrameInfo().DataPrecision }

func (dec *Decoder) MaxHSampFactor() int { return dec.p.FrameInfo().MaxHSampFactor }

func (dec *Decoder) MaxVSampFactor() int { return dec.p.FrameInfo().MaxVSampFactor }

func (dec *Decoder) MinDCTHScaledSize() int { return dec.p.FrameInfo().MinDCTHScaledSize }

func (dec *Decoder) MinDCTVScaledSize() int { return dec.p.FrameInfo().MinDCTVScaledSize }

func (dec *Decoder) BlockSize() int { return dec.p.FrameInfo().BlockSize }

func (dec *Decoder) ScaleNum() uint { return dec.p.FrameInfo().ScaleNum }

func (dec *Decoder) ScaleDenom() uint { return dec.p.FrameInfo().ScaleDenom }

func (dec *Decoder) IsBaseline() bool { return dec.p.FrameInfo().Baseline }

func (dec *Decoder) IsProgressive() bool { return dec.p.FrameInfo().Progressive }

func (dec *Decoder) IsArithmetic() bool { return dec.p.FrameInfo().Arithmetic }

func (dec *Decoder) InputComplete() bool { return dec.p.FrameInfo().InputComplete }

func (dec *Decoder) HasMultipleScans() bool { return dec.p.FrameInfo().HasMultipleScans }

func (dec *Decoder) InputScanNumber() int { return dec.p.FrameInfo().InputScanNumber }

func (dec *Decoder) OutputScanNumber() int { return dec.p.FrameInfo().OutputScanNumber }

func (dec *Decoder) RecommendedOutputBufferHeight() int { return dec.p.FrameInfo().RecOutbufHeight }

// RawDataLinesPerIMCURow returns the max_lines value required for one
// jpeg_read_raw_data call.
func (dec *Decoder) RawDataLinesPerIMCURow() int {
	info := dec.p.FrameInfo()
	return info.MaxVSampFactor * info.MinDCTVScaledSize
}

func (dec *Decoder) CalcOutputDimensions() {
	if dec.isActiveOutput() {
		return
	}
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	dec.p.SetDoFancyUpsampling(dec.DoFancyUpsampling)
	dec.p.SetDisableChromaIDCTScaling(dec.DisableChromaIDCTScaling)
	dec.p.CalcOutputDimensions()
}

func (dec *Decoder) JFIFInfo() (saw bool, major, minor, densityUnit uint8, xDensity, yDensity uint16) {
	return dec.p.JFIFInfo()
}

func (dec *Decoder) AdobeInfo() (saw bool, transform uint8) {
	return dec.p.AdobeInfo()
}

func (dec *Decoder) RestartInterval() uint {
	return dec.p.FrameInfo().RestartInterval
}

func (dec *Decoder) CCIR601Sampling() bool {
	return dec.p.FrameInfo().CCIR601Sampling
}

func (dec *Decoder) ScanParameters() ScanParameters {
	sl := dec.p.ScanLayout()
	return ScanParameters{
		ComponentsInScan:    sl.CompsInScan,
		MCUsPerRow:          sl.MCUsPerRow,
		MCURowsInScan:       sl.MCURowsInScan,
		BlocksInMCU:         sl.BlocksInMCU,
		SpectralStart:       sl.Ss,
		SpectralEnd:         sl.Se,
		ApproxHigh:          sl.Ah,
		ApproxLow:           sl.Al,
		LimitingSpectralEnd: sl.LimSe,
	}
}

func (dec *Decoder) ArithmeticConditioningTable(index int) (dcL, dcU, acK uint8, ok bool) {
	return dec.p.ArithmeticConditioningTable(index)
}

func (dec *Decoder) ArithmeticConditioningTables() (dcL, dcU, acK [domain.NumArithTbls]uint8) {
	return dec.p.ArithmeticConditioningTables()
}

func (dec *Decoder) Components() []Component {
	return dec.p.Components()
}

func (dec *Decoder) QuantizationTable(index int) (values [64]uint16, sent bool, ok bool) {
	return dec.p.QuantizationTable(index)
}

func (dec *Decoder) HuffmanTable(index int, dc bool) (bits [17]uint8, values [256]uint8, sent bool, ok bool) {
	return dec.p.HuffmanTable(index, dc)
}

// MemoryUsed reports the bytes currently reserved by the decoder's internal
// memory budget (saved markers, scan buffers, component planes, coefficient arrays).
func (dec *Decoder) MemoryUsed() int64 {
	used := dec.mem.used
	if extra := dec.p.SavedBytes() - dec.memSavedCharged; extra > 0 {
		used += extra
	}
	return used
}
