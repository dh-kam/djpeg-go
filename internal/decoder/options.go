package decoder

import (
	"context"
	"errors"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

// SetContext configures an optional context checked cooperatively during
// decoding. A nil or non-cancellable context clears cancellation checking so
// hot loops incur no overhead.
func (dec *Decoder) SetContext(ctx context.Context) {
	if ctx == nil || ctx.Done() == nil {
		dec.ctx = nil
		dec.p.SetContext(nil)
		return
	}
	dec.ctx = ctx
	dec.p.SetContext(ctx)
}

func (dec *Decoder) SetIDCTMethod(method domain.IDCTMethod) {
	if dec.isActiveOutput() {
		return
	}
	switch method {
	case domain.IDCTIFast, domain.IDCTFloat:
		dec.idctMethod = method
	default:
		dec.idctMethod = domain.IDCTISlow
	}
}

func (dec *Decoder) SetFancyUpsampling(fancy bool) {
	if dec.isActiveOutput() {
		return
	}
	dec.DoFancyUpsampling = fancy
	dec.p.SetDoFancyUpsampling(fancy)
}

func (dec *Decoder) SetChromaIDCTScaling(enabled bool) {
	if dec.isActiveOutput() {
		return
	}
	dec.DisableChromaIDCTScaling = !enabled
	dec.p.SetDisableChromaIDCTScaling(!enabled)
}

// SetRawDataOut configures libjpeg-style raw_data_out mode.
func (dec *Decoder) SetRawDataOut(enabled bool) {
	if dec.isActiveOutput() {
		return
	}
	dec.p.SetRawDataOut(enabled)
}

// SetScale configures libjpeg's scale_num and scale_denom parameters.
func (dec *Decoder) SetScale(numerator, denominator uint) {
	if dec.isActiveOutput() {
		return
	}
	dec.p.SetScale(numerator, denominator)
}

// SetOutputGamma configures libjpeg's output_gamma parameter.
func (dec *Decoder) SetOutputGamma(gamma float64) {
	if dec.isActiveOutput() {
		return
	}
	dec.p.SetOutputGamma(gamma)
}

// SetBlockSmoothing configures libjpeg's do_block_smoothing parameter.
func (dec *Decoder) SetBlockSmoothing(enabled bool) {
	if dec.isActiveOutput() {
		return
	}
	dec.p.SetBlockSmoothing(enabled)
}

// SetInputColorSpace overrides the JPEG sample colorspace inferred from
// markers and component IDs. Passing domain.CSUnknown resets to the
// header-inferred default.
func (dec *Decoder) SetInputColorSpace(space domain.ColorSpace) error {
	if dec.isActiveOutput() {
		return errBadState
	}
	switch space {
	case domain.CSUnknown:
		dec.inputColorSpace.clear()
		if dec.headerParsed {
			dec.p.SetJPEGColorSpace(dec.defaultJPEGColorSpace)
			dec.p.SetOutColorSpace(dec.defaultOutColorSpace)
			dec.applyOutputColorSpaceOverride()
		}
		return nil
	case domain.CSGrayScale, domain.CSRGB, domain.CSYCbCr, domain.CSCMYK, domain.CSYCCK, domain.CSBGRGB, domain.CSBGYCC:
		dec.inputColorSpace.set(space)
		dec.applyInputColorSpaceOverride()
		dec.applyOutputColorSpaceOverride()
		return nil
	default:
		return errors.New("jpeg: unsupported input colorspace")
	}
}

// SetOutputColorSpace forces the decoded output colorspace. Passing
// domain.CSUnknown resets to the default output color space.
func (dec *Decoder) SetOutputColorSpace(space domain.ColorSpace) error {
	if dec.isActiveOutput() {
		return errBadState
	}
	switch space {
	case domain.CSUnknown:
		dec.outputColorSpace.clear()
		if dec.headerParsed {
			if inCS, ok := dec.inputColorSpace.get(); ok {
				if out, ok := domain.DefaultOutputColorSpace(inCS); ok {
					dec.p.SetOutColorSpace(out)
				} else {
					dec.p.SetOutColorSpace(dec.defaultOutColorSpace)
				}
			} else {
				dec.p.SetOutColorSpace(dec.defaultOutColorSpace)
			}
		}
		return nil
	case domain.CSGrayScale, domain.CSRGB, domain.CSYCbCr, domain.CSCMYK, domain.CSYCCK, domain.CSBGRGB, domain.CSBGYCC:
		dec.outputColorSpace.set(space)
		dec.applyOutputColorSpaceOverride()
		return nil
	default:
		return errors.New("jpeg: unsupported output colorspace")
	}
}

// SetColorTransform overrides the inverse color transform inferred from the
// stream metadata. Passing domain.CTAuto resets to the header-inferred value.
func (dec *Decoder) SetColorTransform(transform domain.ColorTransform) error {
	if dec.isActiveOutput() {
		return errBadState
	}
	switch transform {
	case domain.CTAuto:
		dec.colorTransform.clear()
		if dec.headerParsed {
			dec.p.SetColorTransform(dec.defaultColorTransform)
		}
		return nil
	case domain.CTNone, domain.CTSubtractGreen:
		dec.colorTransform.set(transform)
		dec.applyColorTransformOverride()
		return nil
	default:
		return errors.New("jpeg: unsupported color transform")
	}
}

// SaveMarkers configures APPn or COM marker retention before ReadHeader.
func (dec *Decoder) SaveMarkers(markerCode int, lengthLimit uint) error {
	return dec.p.SaveMarkers(markerCode, lengthLimit)
}

// SetMarkerProcessor configures APPn or COM marker callback processing before
// ReadHeader.
func (dec *Decoder) SetMarkerProcessor(markerCode int, processor func(SavedMarker) error) error {
	return dec.p.SetMarkerProcessor(markerCode, processor)
}

// SavedMarkers returns a copy of markers retained while reading the header.
func (dec *Decoder) SavedMarkers() []SavedMarker {
	return dec.p.SavedMarkers()
}

// SetMaxMemory sets an approximate upper bound for decoder-owned buffers.
func (dec *Decoder) SetMaxMemory(bytes int64) error {
	if bytes < 0 {
		return errors.New("jpeg: negative max memory")
	}
	dec.mem.limit = bytes
	dec.p.SetMaxMarkerBytes(bytes)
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
	dec.p.SetJPEGColorSpace(cs)
	if out, ok := domain.DefaultOutputColorSpace(cs); ok {
		dec.p.SetOutColorSpace(out)
	}
}

func (dec *Decoder) applyOutputColorSpaceOverride() {
	if cs, ok := dec.outputColorSpace.get(); ok {
		dec.p.SetOutColorSpace(cs)
	}
}

func (dec *Decoder) applyColorTransformOverride() {
	if ct, ok := dec.colorTransform.get(); ok {
		dec.p.SetColorTransform(ct)
	}
}
