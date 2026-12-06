package decoder

import (
	"github.com/dh-kam/djpeg-go/internal/colorconv"
	"github.com/dh-kam/djpeg-go/internal/marker"
	"github.com/dh-kam/djpeg-go/internal/render"
)

func (defaultStages) NewRenderer(d *marker.Decompressor, opts rendererOptions) rowRenderer {
	cfg := render.Config{
		JPEGColorSpace:           d.JPEGColorSpace,
		OutColorSpace:            d.OutColorSpace,
		ColorTransform:           d.ColorTransform,
		NumComponents:            d.NumComponents,
		OutputComponents:         d.OutputComponents,
		OutputWidth:              d.OutputWidth,
		MaxHSampFactor:           d.MaxHSampFactor,
		MaxVSampFactor:           d.MaxVSampFactor,
		MinDCTHScaledSize:        d.MinDCTHScaledSize,
		MinDCTVScaledSize:        d.MinDCTVScaledSize,
		FancyUpsampling:          opts.fancyUpsampling,
		DisableChromaIDCTScaling: opts.disableChromaIDCTScaling,
		SawAdobeMarker:           d.SawAdobeMarker,
		CompInfo:                 make([]render.Component, d.NumComponents),
	}
	for i := range cfg.CompInfo {
		c := &d.CompInfo[i]
		cfg.CompInfo[i] = render.Component{
			HSampFactor:   c.HSampFactor,
			VSampFactor:   c.VSampFactor,
			DCHScaledSize: c.DCHScaledSize,
			DCVScaledSize: c.DCVScaledSize,

			DownsampledWidth:  c.DownsampledWidth,
			DownsampledHeight: c.DownsampledHeight,
		}
	}
	// The unscaled-chroma pipeline mirrors libjpeg-turbo, so it also uses its
	// color conversion coefficients.
	constants := colorconv.ConstantsIJG
	if opts.disableChromaIDCTScaling {
		constants = colorconv.ConstantsTurbo
	}
	return render.New(cfg, colorconv.NewTablesFor(d.JPEGColorSpace, d.OutColorSpace, constants))
}
