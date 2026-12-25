package decoder

import (
	"github.com/dh-kam/djpeg-go/internal/colorconv"
	"github.com/dh-kam/djpeg-go/internal/render"
)

func (defaultStages) NewRenderer(p frameParser, opts rendererOptions) rowRenderer {
	info := p.FrameInfo()
	sawAdobe, _ := p.AdobeInfo()
	comps := p.Components()
	cfg := render.Config{
		JPEGColorSpace:           info.JPEGColorSpace,
		OutColorSpace:            info.OutColorSpace,
		ColorTransform:           info.ColorTransform,
		NumComponents:            info.NumComponents,
		OutputComponents:         info.OutputComponents,
		OutputWidth:              info.OutputWidth,
		MaxHSampFactor:           info.MaxHSampFactor,
		MaxVSampFactor:           info.MaxVSampFactor,
		MinDCTHScaledSize:        info.MinDCTHScaledSize,
		MinDCTVScaledSize:        info.MinDCTVScaledSize,
		FancyUpsampling:          opts.fancyUpsampling,
		DisableChromaIDCTScaling: opts.disableChromaIDCTScaling,
		SawAdobeMarker:           sawAdobe,
		CompInfo:                 make([]render.Component, len(comps)),
	}
	for i, c := range comps {
		cfg.CompInfo[i] = render.Component{
			HSampFactor:       c.HSampFactor,
			VSampFactor:       c.VSampFactor,
			DCHScaledSize:     c.DCTHScaledSize,
			DCVScaledSize:     c.DCTVScaledSize,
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
	return render.New(cfg, colorconv.NewTablesFor(info.JPEGColorSpace, info.OutColorSpace, constants))
}
