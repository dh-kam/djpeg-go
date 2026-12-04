// Package magick is an ImageMagick based reference decoder. It exists only so
// that this repository can judge rendering parity between the pure-Go decoder
// and ImageMagick.
//
// It is internal on purpose: Go's internal-package rule keeps it unreachable
// from other modules (such as pdf-go), and the public codec package neither
// imports it nor exposes a backend or Config field for it.
package magick

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/internal/portable"
)

// Defaults used by New.
const (
	DefaultBinary  = "convert"
	DefaultTimeout = 10 * time.Second
)

// Runner executes an external command with stdin and returns its stdout. Tests
// substitute a fake.
type Runner func(ctx context.Context, binary string, args []string, stdin []byte) ([]byte, error)

// Options configures a Decoder.
type Options struct {
	// Binary is the ImageMagick executable ("convert" for IM6, "magick" for IM7).
	Binary string
	// Timeout bounds each invocation.
	Timeout time.Duration
	// Defaults are djpeg options applied to every call.
	Defaults []djpeg.Option
	// Runner overrides command execution; nil runs the real binary.
	Runner Runner
}

// Decoder decodes JPEGs through ImageMagick and normalizes the result into
// *djpeg.Raster. It has the same method set as codec.Decoder.
//
// CMYK32 samples follow the libjpeg raw polarity (see package codec); the
// polarity assumption is that ImageMagick turns Adobe's inverted CMYK into true
// CMYK whenever an Adobe APP14 marker is present.
type Decoder struct {
	opts Options
}

// New returns a Decoder, filling defaults for unset fields.
func New(opts Options) *Decoder {
	if opts.Binary == "" {
		opts.Binary = DefaultBinary
	}
	if opts.Timeout == 0 {
		opts.Timeout = DefaultTimeout
	}
	if opts.Runner == nil {
		opts.Runner = RunCommand
	}
	return &Decoder{opts: opts}
}

// RunCommand is the real Runner built on os/exec.
func RunCommand(ctx context.Context, binary string, args []string, stdin []byte) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(binary), ctxErr)
		}
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 512 {
			msg = msg[:512] + "..."
		}
		if msg != "" {
			return nil, fmt.Errorf("%s: %w: %s", filepath.Base(binary), err, msg)
		}
		return nil, fmt.Errorf("%s: %w", filepath.Base(binary), err)
	}
	return stdout.Bytes(), nil
}

func (d *Decoder) plan(data []byte, opts []djpeg.Option) (*portable.Info, djpeg.PixelFormat, djpeg.PixelFormat, error) {
	info, err := portable.Scan(data)
	if err != nil {
		return nil, 0, 0, err
	}
	o := portable.ResolveOptions(portable.Merge(d.opts.Defaults, opts))
	want, err := info.PlanFormat(&o)
	if err != nil {
		return nil, 0, 0, err
	}
	native, err := info.NativeFormat()
	if err != nil {
		return nil, 0, 0, err
	}
	return info, native, want, nil
}

// DecodeConfig derives metadata from the JPEG header without spawning a process.
func (d *Decoder) DecodeConfig(r io.Reader, opts ...djpeg.Option) (djpeg.Config, error) {
	data, err := portable.ReadAll(r)
	if err != nil {
		return djpeg.Config{}, err
	}
	info, _, want, err := d.plan(data, opts)
	if err != nil {
		return djpeg.Config{}, err
	}
	return info.Config(want), nil
}

// args builds the command line that writes the native sample layout to stdout.
func args(native djpeg.PixelFormat) []string {
	a := []string{"jpeg:-", "-depth", "8"}
	switch native {
	case djpeg.PixelFormatGray8:
		a = append(a, "-colorspace", "Gray", "pgm:-")
	case djpeg.PixelFormatCMYK32:
		a = append(a, "-colorspace", "CMYK", "cmyk:-")
	default:
		a = append(a, "-colorspace", "sRGB", "ppm:-")
	}
	return a
}

// DecodeRaster decodes the JPEG with ImageMagick.
func (d *Decoder) DecodeRaster(r io.Reader, opts ...djpeg.Option) (*djpeg.Raster, error) {
	data, err := portable.ReadAll(r)
	if err != nil {
		return nil, err
	}
	info, native, want, err := d.plan(data, opts)
	if err != nil {
		return nil, err
	}

	ctx := context.Background()
	if d.opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d.opts.Timeout)
		defer cancel()
	}
	out, err := d.opts.Runner(ctx, d.opts.Binary, args(native), data)
	if err != nil {
		return nil, fmt.Errorf("imagemagick decode failed: %w", err)
	}

	var raster *djpeg.Raster
	if native == djpeg.PixelFormatCMYK32 {
		raster, err = portable.RawRasterFromBytes(out, info.Width, info.Height, native)
		if err != nil {
			return nil, err
		}
		if info.SawAdobe {
			portable.InvertSamples(raster.Pix)
		}
	} else {
		raster, err = portable.ParsePNM(out)
		if err != nil {
			return nil, err
		}
		if raster.Format != native {
			return nil, fmt.Errorf("magick: imagemagick returned %s, want %s", raster.Format, native)
		}
	}
	if raster.Rect.Dx() != info.Width || raster.Rect.Dy() != info.Height {
		return nil, fmt.Errorf("%w: imagemagick returned %dx%d, header says %dx%d",
			djpeg.ErrInvalidJPEG, raster.Rect.Dx(), raster.Rect.Dy(), info.Width, info.Height)
	}
	return portable.ConvertRaster(raster, want)
}
