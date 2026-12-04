package codec

import (
	"io"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/internal/portable"
)

// djpegDecoder delegates to the pure-Go libjpeg port.
type djpegDecoder struct {
	defaults []djpeg.Option
}

func (d *djpegDecoder) DecodeRaster(r io.Reader, opts ...djpeg.Option) (*djpeg.Raster, error) {
	return djpeg.DecodeRaster(r, portable.Merge(d.defaults, opts)...)
}

func (d *djpegDecoder) DecodeConfig(r io.Reader, opts ...djpeg.Option) (djpeg.Config, error) {
	return djpeg.DecodeRasterConfig(r, portable.Merge(d.defaults, opts)...)
}
