package decoder

import (
	"errors"
	"strings"

	"github.com/dh-kam/djpeg-go/internal/domain"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

func (dec *Decoder) SetIDCTMethod(method string) {
	switch method {
	case "fast":
		dec.idctMethod = domain.IDCTIFast
	case "float":
		dec.idctMethod = domain.IDCTFloat
	default:
		dec.idctMethod = domain.IDCTISlow
	}
}

func (dec *Decoder) SetFancyUpsampling(fancy bool) {
	dec.DoFancyUpsampling = fancy
	dec.d.DoFancyUpsampling = fancy
}

func (dec *Decoder) SetChromaIDCTScaling(enabled bool) {
	dec.DisableChromaIDCTScaling = !enabled
	dec.d.DisableChromaIDCTScaling = !enabled
}

// SetRawDataOut configures libjpeg-style raw_data_out mode.
func (dec *Decoder) SetRawDataOut(enabled bool) {
	dec.d.RawDataOut = enabled
}

// SetScale configures libjpeg's scale_num and scale_denom parameters.
func (dec *Decoder) SetScale(numerator, denominator uint) {
	dec.d.ScaleNum = numerator
	dec.d.ScaleDenom = denominator
}

// SetOutputGamma configures libjpeg's output_gamma parameter.
func (dec *Decoder) SetOutputGamma(gamma float64) {
	dec.d.OutputGamma = gamma
}

// SetBlockSmoothing configures libjpeg's do_block_smoothing parameter.
func (dec *Decoder) SetBlockSmoothing(enabled bool) {
	dec.d.DoBlockSmoothing = enabled
}

// SetInputColorSpace overrides the JPEG sample colorspace inferred from
// markers and component IDs. It is intended for containers such as PDF that
// carry colorspace metadata outside the JPEG stream.
func (dec *Decoder) SetInputColorSpace(space string) error {
	var cs domain.ColorSpace
	switch strings.ToLower(strings.TrimSpace(space)) {
	case "", "auto":
		dec.inputColorSpace.clear()
		if dec.headerParsed {
			dec.d.JPEGColorSpace = dec.defaultJPEGColorSpace
			dec.d.OutColorSpace = dec.defaultOutColorSpace
			dec.applyOutputColorSpaceOverride()
		}
		return nil
	case "gray", "grey", "grayscale", "greyscale":
		cs = domain.CSGrayScale
	case "rgb":
		cs = domain.CSRGB
	case "ycbcr", "ycc":
		cs = domain.CSYCbCr
	case "cmyk":
		cs = domain.CSCMYK
	case "ycck":
		cs = domain.CSYCCK
	case "bgrgb", "bg-rgb", "big-gamut-rgb":
		cs = domain.CSBGRGB
	case "bgycc", "bg-ycc", "bgycbcr", "bg-ycbcr", "big-gamut-ycc", "big-gamut-ycbcr":
		cs = domain.CSBGYCC
	default:
		return errors.New("jpeg: unsupported input colorspace")
	}
	dec.inputColorSpace.set(cs)
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	return nil
}

// SetOutputColorSpace forces the decoded output colorspace.
func (dec *Decoder) SetOutputColorSpace(space string) error {
	var cs domain.ColorSpace
	switch strings.ToLower(strings.TrimSpace(space)) {
	case "", "auto", "default":
		dec.outputColorSpace.clear()
		if dec.headerParsed {
			if inCS, ok := dec.inputColorSpace.get(); ok {
				if out, ok := domain.DefaultOutputColorSpace(inCS); ok {
					dec.d.OutColorSpace = out
				} else {
					dec.d.OutColorSpace = dec.defaultOutColorSpace
				}
			} else {
				dec.d.OutColorSpace = dec.defaultOutColorSpace
			}
		}
		return nil
	case "gray", "grey", "grayscale", "greyscale":
		cs = domain.CSGrayScale
	case "rgb":
		cs = domain.CSRGB
	case "ycbcr", "ycc":
		cs = domain.CSYCbCr
	case "cmyk":
		cs = domain.CSCMYK
	case "ycck":
		cs = domain.CSYCCK
	case "bgrgb", "bg-rgb", "big-gamut-rgb":
		cs = domain.CSBGRGB
	case "bgycc", "bg-ycc", "bgycbcr", "bg-ycbcr", "big-gamut-ycc", "big-gamut-ycbcr":
		cs = domain.CSBGYCC
	default:
		return errors.New("jpeg: unsupported output colorspace")
	}
	dec.outputColorSpace.set(cs)
	dec.applyOutputColorSpaceOverride()
	return nil
}

// SetColorTransform overrides the inverse color transform inferred from the
// stream metadata.
func (dec *Decoder) SetColorTransform(transform string) error {
	var ct domain.ColorTransform
	switch strings.ToLower(strings.TrimSpace(transform)) {
	case "", "auto", "default":
		dec.colorTransform.clear()
		if dec.headerParsed {
			dec.d.ColorTransform = dec.defaultColorTransform
		}
		return nil
	case "none", "0":
		ct = domain.CTNone
	case "subtract-green", "subtractgreen", "rgb1", "1":
		ct = domain.CTSubtractGreen
	default:
		return errors.New("jpeg: unsupported color transform")
	}
	dec.colorTransform.set(ct)
	dec.applyColorTransformOverride()
	return nil
}

// SaveMarkers configures APPn or COM marker retention before ReadHeader.
func (dec *Decoder) SaveMarkers(markerCode int, lengthLimit uint) error {
	if markerCode != marker.M_COM && (markerCode < marker.M_APP0 || markerCode > marker.M_APP15) {
		return errors.New("jpeg: unsupported marker save code")
	}
	dec.d.SaveMarkers(markerCode, lengthLimit)
	return nil
}

// SetMarkerProcessor configures APPn or COM marker callback processing before
// ReadHeader.
func (dec *Decoder) SetMarkerProcessor(markerCode int, processor func(SavedMarker) error) error {
	if markerCode != marker.M_COM && (markerCode < marker.M_APP0 || markerCode > marker.M_APP15) {
		return errors.New("jpeg: unsupported marker processor code")
	}
	if processor == nil {
		return errors.New("jpeg: nil marker processor")
	}
	dec.d.SetMarkerDataProcessor(markerCode, func(code int, originalLength uint, data []byte) error {
		payload := make([]byte, len(data))
		copy(payload, data)
		return processor(SavedMarker{
			Code:           code,
			OriginalLength: originalLength,
			Data:           payload,
		})
	})
	return nil
}

// SavedMarkers returns a copy of markers retained while reading the header.
func (dec *Decoder) SavedMarkers() []SavedMarker {
	var out []SavedMarker
	for cur := dec.d.MarkerList; cur != nil; cur = cur.Next {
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

// SetMaxMemory sets an approximate upper bound for decoder-owned buffers.
func (dec *Decoder) SetMaxMemory(bytes int64) error {
	if bytes < 0 {
		return errors.New("jpeg: negative max memory")
	}
	dec.mem.limit = bytes
	dec.d.MaxMarkerBytes = bytes
	return nil
}

// override is an optional caller-supplied value.
type override[T any] struct {
	value T
	isSet bool
}

func (o *override[T]) set(v T)       { o.value, o.isSet = v, true }
func (o *override[T]) clear()        { *o = override[T]{} }
func (o override[T]) get() (T, bool) { return o.value, o.isSet }

func (dec *Decoder) applyInputColorSpaceOverride() {
	cs, ok := dec.inputColorSpace.get()
	if !ok {
		return
	}
	dec.d.JPEGColorSpace = cs
	if out, ok := domain.DefaultOutputColorSpace(cs); ok {
		dec.d.OutColorSpace = out
	}
}

func (dec *Decoder) applyOutputColorSpaceOverride() {
	if cs, ok := dec.outputColorSpace.get(); ok {
		dec.d.OutColorSpace = cs
	}
}

func (dec *Decoder) applyColorTransformOverride() {
	if ct, ok := dec.colorTransform.get(); ok {
		dec.d.ColorTransform = ct
	}
}
