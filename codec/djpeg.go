package codec

import (
	"context"
	"io"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/internal/portable"
)

// djpegDecoder delegates to the pure-Go libjpeg port.
type djpegDecoder struct {
	defaults []djpeg.Option
}

var (
	_ contextBackend = (*djpegDecoder)(nil)
	_ optionsBackend = (*djpegDecoder)(nil)
)

func (d *djpegDecoder) DecodeRasterOptions(_ context.Context, r io.Reader, opts *djpeg.Options) (*djpeg.Raster, error) {
	return djpeg.DecodeRasterWithOptions(r, opts)
}

func (d *djpegDecoder) DecodeConfigOptions(_ context.Context, r io.Reader, opts *djpeg.Options) (djpeg.Config, error) {
	return djpeg.DecodeRasterConfigWithOptions(r, opts)
}

func (d *djpegDecoder) DecodeRaster(r io.Reader, opts ...djpeg.Option) (*djpeg.Raster, error) {
	return djpeg.DecodeRaster(r, portable.Merge(d.defaults, opts)...)
}

func (d *djpegDecoder) DecodeConfig(r io.Reader, opts ...djpeg.Option) (djpeg.Config, error) {
	return djpeg.DecodeRasterConfig(r, portable.Merge(d.defaults, opts)...)
}

func (d *djpegDecoder) DecodeRasterContext(ctx context.Context, r io.Reader, opts ...djpeg.Option) (*djpeg.Raster, error) {
	all := portable.Merge(d.defaults, opts)
	resolved := portable.ResolveOptions(all)
	effectiveCtx, stop := mergeContexts(ctx, resolved.Context)
	defer stop()
	if effectiveCtx != nil && effectiveCtx.Done() != nil {
		all = append(append([]djpeg.Option(nil), all...), djpeg.WithContext(effectiveCtx))
	}
	return djpeg.DecodeRaster(r, all...)
}

func (d *djpegDecoder) DecodeConfigContext(ctx context.Context, r io.Reader, opts ...djpeg.Option) (djpeg.Config, error) {
	all := portable.Merge(d.defaults, opts)
	resolved := portable.ResolveOptions(all)
	effectiveCtx, stop := mergeContexts(ctx, resolved.Context)
	defer stop()
	if effectiveCtx != nil && effectiveCtx.Done() != nil {
		all = append(append([]djpeg.Option(nil), all...), djpeg.WithContext(effectiveCtx))
	}
	return djpeg.DecodeRasterConfig(r, all...)
}
