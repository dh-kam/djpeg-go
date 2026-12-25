package djpeg

import (
	"context"
	"fmt"
	"image/color"
	"math"

	internaldecoder "github.com/dh-kam/djpeg-go/internal/decoder"
	internaloutput "github.com/dh-kam/djpeg-go/internal/output"
)

// SetIDCT selects the inverse DCT method for subsequent output passes. It must
// be called before StartDecompress.
func (d *Decoder) SetIDCT(method IDCTMethod) error {
	if err := d.ensureNotStarted("SetIDCT"); err != nil {
		return err
	}
	if _, err := method.domainMethod(); err != nil {
		return err
	}
	d.opts.IDCT = method
	return nil
}

// SetUpsampling selects chroma upsampling behavior for subsequent output
// passes. It must be called before StartDecompress.
func (d *Decoder) SetUpsampling(mode UpsamplingMode) error {
	if err := d.ensureNotStarted("SetUpsampling"); err != nil {
		return err
	}
	if _, err := mode.fancy(); err != nil {
		return err
	}
	d.opts.Upsampling = mode
	return nil
}

// SetCompatibility selects a decoder compatibility profile. It must be called
// before StartDecompress.
func (d *Decoder) SetCompatibility(mode CompatibilityMode) error {
	if err := d.ensureNotStarted("SetCompatibility"); err != nil {
		return err
	}
	if _, err := mode.chromaIDCTScaling(); err != nil {
		return err
	}
	d.opts.Compatibility = mode
	return nil
}

// SetChromaIDCTScaling overrides compatibility-profile chroma IDCT scaling. It
// must be called before StartDecompress.
func (d *Decoder) SetChromaIDCTScaling(enabled bool) error {
	if err := d.ensureNotStarted("SetChromaIDCTScaling"); err != nil {
		return err
	}
	if enabled {
		d.opts.ChromaIDCTScaling = ChromaIDCTScalingEnabled
	} else {
		d.opts.ChromaIDCTScaling = ChromaIDCTScalingDisabled
	}
	return nil
}

// SetInputColorSpace overrides the JPEG sample color space inferred from
// markers. It mirrors assigning jpeg_color_space after ReadHeader and before
// StartDecompress.
func (d *Decoder) SetInputColorSpace(space InputColorSpace) error {
	if err := d.ensureNotStarted("SetInputColorSpace"); err != nil {
		return err
	}
	if _, err := space.domainColorSpace(); err != nil {
		return err
	}
	d.opts.InputColorSpace = space
	return nil
}

// SetOutputColorSpace forces decoded output pixels into a supported output
// color space. It mirrors assigning out_color_space after ReadHeader and before
// StartDecompress.
func (d *Decoder) SetOutputColorSpace(space ColorSpace) error {
	if err := d.ensureNotStarted("SetOutputColorSpace"); err != nil {
		return err
	}
	if _, err := space.domainColorSpace(); err != nil {
		return err
	}
	d.opts.OutputColorSpace = space
	return nil
}

// SetColorTransform overrides the inverse color transform used for RGB-style
// JPEG data. It must be called before StartDecompress.
func (d *Decoder) SetColorTransform(transform ColorTransform) error {
	if err := d.ensureNotStarted("SetColorTransform"); err != nil {
		return err
	}
	if _, err := transform.domainTransform(); err != nil {
		return err
	}
	d.opts.ColorTransform = transform
	return nil
}

// SetScale sets the facade output scaling ratio. Use 0/0 to reset to the
// decoder default. It must be called before StartDecompress.
func (d *Decoder) SetScale(numerator, denominator int) error {
	if err := d.ensureNotStarted("SetScale"); err != nil {
		return err
	}
	next := d.opts
	next.ScaleNumerator = numerator
	next.ScaleDenominator = denominator
	if _, _, err := next.scaleSize(); err != nil {
		return err
	}
	if err := d.validateOptionsCandidate(next); err != nil {
		return err
	}
	d.opts = next
	return nil
}

// SetRawDataOutput controls libjpeg's raw_data_out parameter. It must be
// called before StartDecompress.
func (d *Decoder) SetRawDataOutput(enabled bool) error {
	if err := d.ensureNotStarted("SetRawDataOutput"); err != nil {
		return err
	}
	next := d.opts
	next.RawDataOut = enabled
	if err := d.validateOptionsCandidate(next); err != nil {
		return err
	}
	d.opts = next
	return nil
}

// SetBufferedImage controls libjpeg's buffered_image parameter. It must be
// called before StartDecompress.
func (d *Decoder) SetBufferedImage(enabled bool) error {
	if err := d.ensureNotStarted("SetBufferedImage"); err != nil {
		return err
	}
	next := d.opts
	next.BufferedImage = enabled
	if err := d.validateOptionsCandidate(next); err != nil {
		return err
	}
	d.opts = next
	return nil
}

// SetMaxMemory sets an approximate upper bound, in bytes, for decoder-owned
// buffers. It must be called before StartDecompress.
func (d *Decoder) SetMaxMemory(bytes int64) error {
	if err := d.ensureNotStarted("SetMaxMemory"); err != nil {
		return err
	}
	if bytes < 0 {
		return fmt.Errorf("%w: max memory must be non-negative", ErrInvalidOption)
	}
	d.opts.MaxMemoryBytes = bytes
	return nil
}

// SetOutputGamma controls libjpeg's output_gamma parameter. A positive finite
// value is required, and the method must be called before StartDecompress.
func (d *Decoder) SetOutputGamma(gamma float64) error {
	if err := d.ensureNotStarted("SetOutputGamma"); err != nil {
		return err
	}
	if gamma <= 0 || math.IsNaN(gamma) || math.IsInf(gamma, 0) {
		return fmt.Errorf("%w: output gamma must be positive and finite", ErrInvalidOption)
	}
	d.opts.OutputGamma = gamma
	return nil
}

// SetBlockSmoothing controls libjpeg's do_block_smoothing parameter. It must
// be called before StartDecompress.
func (d *Decoder) SetBlockSmoothing(enabled bool) error {
	if err := d.ensureNotStarted("SetBlockSmoothing"); err != nil {
		return err
	}
	if enabled {
		d.opts.BlockSmoothing = BlockSmoothingEnabled
	} else {
		d.opts.BlockSmoothing = BlockSmoothingDisabled
	}
	return nil
}

// SetQuantizeColors controls libjpeg's quantize_colors and
// desired_number_of_colors parameters. It must be called before
// StartDecompress.
func (d *Decoder) SetQuantizeColors(desiredNumColors int) error {
	if err := d.ensureNotStarted("SetQuantizeColors"); err != nil {
		return err
	}
	next := d.opts
	next.QuantizeColors = true
	next.DesiredNumColors = desiredNumColors
	if err := d.validateOptionsCandidate(next); err != nil {
		return err
	}
	d.opts = next
	return nil
}

// SetDitherMode selects the dither mode used for quantized output. It must be
// called before StartDecompress.
func (d *Decoder) SetDitherMode(mode DitherMode) error {
	if err := d.ensureNotStarted("SetDitherMode"); err != nil {
		return err
	}
	next := d.opts
	next.DitherMode = mode
	if err := d.validateOptionsCandidate(next); err != nil {
		return err
	}
	d.opts = next
	return nil
}

// SetQuantizationMode selects one-pass or two-pass generated-colormap
// quantization. It must be called before StartDecompress.
func (d *Decoder) SetQuantizationMode(mode QuantizationMode) error {
	if err := d.ensureNotStarted("SetQuantizationMode"); err != nil {
		return err
	}
	next := d.opts
	next.QuantizationMode = mode
	if err := d.validateOptionsCandidate(next); err != nil {
		return err
	}
	d.opts = next
	return nil
}

// SetColormap requests palette-indexed output with an external colormap. It
// must be called before StartDecompress. Use NewColormap to switch palettes
// after output has been prepared.
func (d *Decoder) SetColormap(palette color.Palette) error {
	if err := d.ensureNotStarted("SetColormap"); err != nil {
		return err
	}
	next := d.opts
	next.QuantizeColors = true
	next.Colormap = clonePalette(palette)
	if err := d.validateOptionsCandidate(next); err != nil {
		return err
	}
	d.opts = next
	return nil
}

// SetProgressMonitor installs or replaces the libjpeg-style progress callback.
func (d *Decoder) SetProgressMonitor(monitor ProgressMonitor) {
	if d == nil {
		return
	}
	d.opts.ProgressMonitor = monitor
}

// SetContext installs or replaces the context checked cooperatively during
// decoding. Passing nil clears the context.
func (d *Decoder) SetContext(ctx context.Context) {
	if d == nil {
		return
	}
	d.opts.Context = ctx
	if d.dec != nil {
		d.dec.SetContext(ctx)
	}
}

func (d *Decoder) materializeMarkerHandlers() {
	if len(d.opts.markerHandlers) > 0 {
		return
	}
	for _, saved := range d.opts.SavedMarkers {
		d.opts.markerHandlers = append(d.opts.markerHandlers, markerHandlerOption{
			kind:  markerHandlerSave,
			saved: saved,
		})
	}
	for _, proc := range d.opts.MarkerProcessors {
		d.opts.markerHandlers = append(d.opts.markerHandlers, markerHandlerOption{
			kind:      markerHandlerProcessor,
			processor: proc,
		})
	}
}

// SaveMarkers configures APPn or COM marker retention before ReadHeader. It
// mirrors libjpeg's jpeg_save_markers API at the facade level.
func (d *Decoder) SaveMarkers(markerCode int, lengthLimit uint) error {
	if err := d.ensureEngine(); err != nil {
		return err
	}
	if err := d.ensureNotStarted("SaveMarkers"); err != nil {
		return err
	}
	option := SavedMarkerOption{Code: markerCode, LengthLimit: lengthLimit}
	if !validSavedMarkerCode(option.Code) {
		return fmt.Errorf("%w: marker code 0x%02x cannot be saved", ErrInvalidOption, option.Code)
	}
	if err := d.dec.SaveMarkers(option.Code, option.LengthLimit); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidOption, err)
	}
	d.materializeMarkerHandlers()
	d.opts.SavedMarkers = append(d.opts.SavedMarkers, option)
	d.opts.markerHandlers = append(d.opts.markerHandlers, markerHandlerOption{
		kind:  markerHandlerSave,
		saved: option,
	})
	return nil
}

// SetMarkerProcessor configures APPn or COM marker callback processing before
// ReadHeader. It mirrors libjpeg's jpeg_set_marker_processor API at the facade
// level.
func (d *Decoder) SetMarkerProcessor(markerCode int, processor MarkerProcessor) error {
	if err := d.ensureEngine(); err != nil {
		return err
	}
	if err := d.ensureNotStarted("SetMarkerProcessor"); err != nil {
		return err
	}
	option := MarkerProcessorOption{Code: markerCode, Processor: processor}
	if err := d.applyMarkerProcessor(option); err != nil {
		return err
	}
	d.materializeMarkerHandlers()
	d.opts.MarkerProcessors = append(d.opts.MarkerProcessors, option)
	d.opts.markerHandlers = append(d.opts.markerHandlers, markerHandlerOption{
		kind:      markerHandlerProcessor,
		processor: option,
	})
	return nil
}

func (d *Decoder) validateOptionsCandidate(opts Options) error {
	current := d.opts
	d.opts = opts
	defer func() {
		d.opts = current
	}()
	if err := d.validateQuantizationOptions(); err != nil {
		return err
	}
	if err := d.validateRawDataOptions(); err != nil {
		return err
	}
	return nil
}

func (d *Decoder) applyOptions() error {
	if d.opts.MaxMemoryBytes < 0 {
		return fmt.Errorf("%w: max memory must be non-negative", ErrInvalidOption)
	}
	if err := d.validateQuantizationOptions(); err != nil {
		return err
	}
	if err := d.validateRawDataOptions(); err != nil {
		return err
	}
	if len(d.opts.markerHandlers) > 0 {
		for _, handler := range d.opts.markerHandlers {
			switch handler.kind {
			case markerHandlerSave:
				if err := d.applySaveMarkers(handler.saved); err != nil {
					return err
				}
			case markerHandlerProcessor:
				if err := d.applyMarkerProcessor(handler.processor); err != nil {
					return err
				}
			}
		}
	} else {
		for _, saved := range d.opts.SavedMarkers {
			if err := d.applySaveMarkers(saved); err != nil {
				return err
			}
		}
		for _, processor := range d.opts.MarkerProcessors {
			if err := d.applyMarkerProcessor(processor); err != nil {
				return err
			}
		}
	}
	idct, err := d.opts.IDCT.domainMethod()
	if err != nil {
		return err
	}
	fancy, err := d.opts.Upsampling.fancy()
	if err != nil {
		return err
	}
	chromaIDCTScaling, err := d.opts.effectiveChromaIDCTScaling()
	if err != nil {
		return err
	}
	inputColorSpace, err := d.opts.InputColorSpace.domainColorSpace()
	if err != nil {
		return err
	}

	d.dec.SetContext(d.opts.Context)
	d.dec.SetIDCTMethod(idct)
	d.dec.SetFancyUpsampling(fancy)
	d.dec.SetChromaIDCTScaling(chromaIDCTScaling)
	d.dec.SetRawDataOut(d.opts.RawDataOut)
	if err := d.applyDecompressionParameters(); err != nil {
		return err
	}
	if err := d.dec.SetInputColorSpace(inputColorSpace); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidOption, err)
	}
	colorTransform, err := d.opts.ColorTransform.domainTransform()
	if err != nil {
		return err
	}
	if err := d.dec.SetColorTransform(colorTransform); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidOption, err)
	}
	outputColorSpace, err := d.opts.OutputColorSpace.domainColorSpace()
	if err != nil {
		return err
	}
	if err := d.dec.SetOutputColorSpace(outputColorSpace); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidOption, err)
	}
	if err := d.dec.SetMaxMemory(d.opts.MaxMemoryBytes); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidOption, err)
	}
	return nil
}

func (d *Decoder) applyDecompressionParameters() error {
	scale, _, err := d.opts.scaleSize()
	if err != nil {
		return err
	}
	d.dec.SetScale(uint(scale), 8)
	if d.opts.OutputGamma != 0 {
		if d.opts.OutputGamma <= 0 || math.IsNaN(d.opts.OutputGamma) || math.IsInf(d.opts.OutputGamma, 0) {
			return fmt.Errorf("%w: output gamma must be positive and finite", ErrInvalidOption)
		}
		d.dec.SetOutputGamma(d.opts.OutputGamma)
	}
	blockSmoothing, explicit, err := d.opts.BlockSmoothing.value()
	if err != nil {
		return err
	}
	if explicit {
		d.dec.SetBlockSmoothing(blockSmoothing)
	}
	return nil
}

func (d *Decoder) applySaveMarkers(option SavedMarkerOption) error {
	if !validSavedMarkerCode(option.Code) {
		return fmt.Errorf("%w: marker code 0x%02x cannot be saved", ErrInvalidOption, option.Code)
	}
	if err := d.dec.SaveMarkers(option.Code, option.LengthLimit); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidOption, err)
	}
	return nil
}

func (d *Decoder) applyMarkerProcessor(option MarkerProcessorOption) error {
	if !validSavedMarkerCode(option.Code) {
		return fmt.Errorf("%w: marker code 0x%02x cannot use a processor", ErrInvalidOption, option.Code)
	}
	if option.Processor == nil {
		return fmt.Errorf("%w: marker code 0x%02x has nil processor", ErrInvalidOption, option.Code)
	}
	err := d.dec.SetMarkerProcessor(option.Code, func(saved internaldecoder.SavedMarker) error {
		payload := make([]byte, len(saved.Data))
		copy(payload, saved.Data)
		return option.Processor(Marker{
			Code:           saved.Code,
			OriginalLength: saved.OriginalLength,
			Data:           payload,
		})
	})
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidOption, err)
	}
	return nil
}

func (d *Decoder) quantizationRequested() bool {
	return d.opts.QuantizeColors || d.opts.Colormap != nil
}

func (d *Decoder) validateQuantizationOptions() error {
	if _, err := d.opts.QuantizationMode.onePass(); err != nil {
		return err
	}
	if !d.quantizationRequested() && d.opts.DitherMode == DitherDefault {
		return nil
	}
	if d.opts.DesiredNumColors < 0 {
		return fmt.Errorf("%w: desired colors must be non-negative", ErrInvalidOption)
	}
	if d.opts.DesiredNumColors == 1 {
		return fmt.Errorf("%w: quantized output needs at least 2 colors", ErrInvalidOption)
	}
	if d.opts.DesiredNumColors > 256 {
		return fmt.Errorf("%w: quantized output supports at most 256 colors", ErrInvalidOption)
	}
	if len(d.opts.Colormap) > 256 {
		return fmt.Errorf("%w: colormap has %d colors, max is 256", ErrInvalidOption, len(d.opts.Colormap))
	}
	if d.opts.Colormap != nil && len(d.opts.Colormap) == 0 {
		return fmt.Errorf("%w: colormap must not be empty", ErrInvalidOption)
	}
	for i, c := range d.opts.Colormap {
		if c == nil {
			return fmt.Errorf("%w: colormap entry %d must not be nil", ErrInvalidOption, i)
		}
	}
	if _, err := d.opts.DitherMode.outputDitherMode(); err != nil {
		return err
	}
	return nil
}

func (d *Decoder) validateRawDataOptions() error {
	if !d.opts.RawDataOut {
		return nil
	}
	if d.quantizationRequested() {
		return fmt.Errorf("%w: raw data output cannot be combined with quantized output", ErrInvalidOption)
	}
	if _, _, err := d.opts.scaleSize(); err != nil {
		return err
	}
	return nil
}

func (d *Decoder) desiredNumColors() int {
	if len(d.opts.Colormap) > 0 {
		return len(d.opts.Colormap)
	}
	if d.opts.DesiredNumColors > 0 {
		return d.opts.DesiredNumColors
	}
	if d.opts.fastDefaultColors {
		return 216
	}
	return 256
}

func (m DitherMode) outputDitherMode() (internaloutput.DitherMode, error) {
	switch m {
	case DitherDefault:
		return internaloutput.DitherDefault, nil
	case DitherNone:
		return internaloutput.DitherNone, nil
	case DitherOrdered:
		return internaloutput.DitherOrdered, nil
	case DitherFloydSteinberg:
		return internaloutput.DitherFS, nil
	default:
		return internaloutput.DitherDefault, fmt.Errorf("%w: unknown dither mode %d", ErrInvalidOption, m)
	}
}
