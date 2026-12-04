package djpeg

import (
	internaldecoder "github.com/dh-kam/djpeg-go/internal/decoder"
)

// Markers returns APPn and COM markers retained while reading the JPEG header.
// Configure retained marker types with WithSavedMarkers before ReadHeader.
func (d *Decoder) Markers() []Marker {
	internal := d.dec.SavedMarkers()
	out := make([]Marker, len(internal))
	for i, m := range internal {
		data := make([]byte, len(m.Data))
		copy(data, m.Data)
		out[i] = Marker{
			Code:           m.Code,
			OriginalLength: m.OriginalLength,
			Data:           data,
		}
	}
	return out
}

// QuantizationTable returns a parsed quantization table after ReadHeader.
func (d *Decoder) QuantizationTable(index int) (QuantizationTable, bool) {
	values, sent, ok := d.dec.QuantizationTable(index)
	if !ok {
		return QuantizationTable{}, false
	}
	return QuantizationTable{Values: values, SentTable: sent}, true
}

// HuffmanTable returns a parsed DC or AC Huffman table after ReadHeader.
func (d *Decoder) HuffmanTable(index int, class HuffmanTableClass) (HuffmanTable, bool) {
	var dc bool
	switch class {
	case HuffmanTableDC:
		dc = true
	case HuffmanTableAC:
		dc = false
	default:
		return HuffmanTable{}, false
	}
	bits, values, sent, ok := d.dec.HuffmanTable(index, dc)
	if !ok {
		return HuffmanTable{}, false
	}
	return HuffmanTable{Bits: bits, Values: values, SentTable: sent}, true
}

// ArithmeticConditioningTable returns the parsed arithmetic conditioning table
// values for index. Values are available after ReadHeader, including defaults
// when no DAC marker has overridden them.
func (d *Decoder) ArithmeticConditioningTable(index int) (ArithmeticConditioningTable, bool) {
	dcL, dcU, acK, ok := d.dec.ArithmeticConditioningTable(index)
	if !ok {
		return ArithmeticConditioningTable{}, false
	}
	return ArithmeticConditioningTable{DCLower: dcL, DCUpper: dcU, ACK: acK}, true
}

// ArithmeticConditioningTables returns all libjpeg arithmetic conditioning
// table values as a copy.
func (d *Decoder) ArithmeticConditioningTables() [16]ArithmeticConditioningTable {
	dcL, dcU, acK := d.dec.ArithmeticConditioningTables()
	var out [16]ArithmeticConditioningTable
	for i := range out {
		out[i] = ArithmeticConditioningTable{
			DCLower: dcL[i],
			DCUpper: dcU[i],
			ACK:     acK[i],
		}
	}
	return out
}

// Components returns parsed JPEG component metadata after ReadHeader.
func (d *Decoder) Components() []Component {
	internal := d.dec.Components()
	out := make([]Component, len(internal))
	for i, comp := range internal {
		out[i] = convertComponent(comp)
	}
	return out
}

func convertComponent(comp internaldecoder.Component) Component {
	return Component{
		ID:                     comp.ID,
		Index:                  comp.Index,
		HSampFactor:            comp.HSampFactor,
		VSampFactor:            comp.VSampFactor,
		QuantizationTableIndex: comp.QuantizationTableIndex,
		DCHuffmanTableIndex:    comp.DCHuffmanTableIndex,
		ACHuffmanTableIndex:    comp.ACHuffmanTableIndex,
		WidthInBlocks:          comp.WidthInBlocks,
		HeightInBlocks:         comp.HeightInBlocks,
		DownsampledWidth:       comp.DownsampledWidth,
		DownsampledHeight:      comp.DownsampledHeight,
		DCTHScaledSize:         comp.DCTHScaledSize,
		DCTVScaledSize:         comp.DCTVScaledSize,
		ComponentNeeded:        comp.ComponentNeeded,
	}
}

// RestartInterval returns the parsed DRI restart interval from the header.
func (d *Decoder) RestartInterval() uint {
	return d.dec.RestartInterval()
}

// ScanParameters returns current SOS/per-scan parameters from the parsed
// header. For baseline JPEGs these are usually Ss=0, Se=63, Ah=0, Al=0.
func (d *Decoder) ScanParameters() ScanParameters {
	return convertScanParameters(d.dec.ScanParameters())
}

// CCIR601Sampling reports whether the stream used the JFIF APP0 extension
// sampling marker that libjpeg exposes as CCIR601_sampling.
func (d *Decoder) CCIR601Sampling() bool {
	return d.dec.CCIR601Sampling()
}

// OutputConfig returns output metadata after Start. Before Start, it returns
// the header-derived configuration.
func (d *Decoder) OutputConfig() Config {
	if d.output.Width != 0 || d.output.Height != 0 {
		return d.output
	}
	return d.header
}

// Header returns the header-derived configuration from the most recent
// ReadHeader call.
func (d *Decoder) Header() Config {
	return d.header
}

// IsBaseline reports whether the JPEG uses baseline DCT coding.
func (d *Decoder) IsBaseline() bool {
	return d.dec.IsBaseline()
}

// IsProgressive reports whether the JPEG uses progressive coding.
func (d *Decoder) IsProgressive() bool {
	return d.dec.IsProgressive()
}

// IsArithmetic reports whether the JPEG uses arithmetic entropy coding.
func (d *Decoder) IsArithmetic() bool {
	return d.dec.IsArithmetic()
}
