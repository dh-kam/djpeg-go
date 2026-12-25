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

var _ contextBackend = (*djpegDecoder)(nil)

func (d *djpegDecoder) DecodeRaster(r io.Reader, opts ...djpeg.Option) (*djpeg.Raster, error) {
	return djpeg.DecodeRaster(r, portable.Merge(d.defaults, opts)...)
}

func (d *djpegDecoder) DecodeConfig(r io.Reader, opts ...djpeg.Option) (djpeg.Config, error) {
	return djpeg.DecodeRasterConfig(r, portable.Merge(d.defaults, opts)...)
}

func (d *djpegDecoder) DecodeRasterContext(ctx context.Context, r io.Reader, opts ...djpeg.Option) (*djpeg.Raster, error) {
	all := portable.Merge(d.defaults, opts)
	if ctx != nil && ctx.Done() != nil {
		all = append(append([]djpeg.Option(nil), all...), djpeg.WithContext(ctx))
	}
	return djpeg.DecodeRaster(r, all...)
}

func (d *djpegDecoder) DecodeConfigContext(ctx context.Context, r io.Reader, opts ...djpeg.Option) (djpeg.Config, error) {
	all := portable.Merge(d.defaults, opts)
	if ctx != nil && ctx.Done() != nil {
		all = append(append([]djpeg.Option(nil), all...), djpeg.WithContext(ctx))
	}
	return djpeg.DecodeRasterConfig(r, all...)
}
