// Package codec is the recommended entry point for using djpeg-go as an SDK.
//
// It puts the pure-Go libjpeg port and Go's image/jpeg behind one Decoder
// interface and a config-driven factory that can chain backends into an ordered
// fallback list. Decoding is context aware, input size can be capped, and every
// result reports which backend produced it.
//
//	dec, err := codec.NewDecoder(codec.Config{
//		Backends:      []codec.Backend{codec.BackendDjpeg, codec.BackendStdlib},
//		MaxInputBytes: 64 << 20,
//	})
//	if err != nil { ... }
//	res, err := dec.DecodeRasterContext(ctx, r)
//	// res.Raster is the pixel data, res.Backend the backend that decoded it.
//
// Backends:
//
//   - BackendDjpeg: the pure-Go libjpeg port in the parent package. It supports
//     every djpeg.Option.
//   - BackendStdlib: Go's image/jpeg, normalized into *djpeg.Raster.
//
// Everything here is pure Go: neither this package nor the root djpeg package
// spawns external processes. (An ImageMagick based reference decoder exists
// only as an internal test helper for rendering-parity checks and is
// deliberately not reachable through this API.)
//
// All backends return the same normalized data:
//
//   - Gray8 for one-component images, RGB24 for three-component images and
//     CMYK32 for four-component images (unless an output color space option
//     selects another supported layout).
//   - CMYK32 samples follow the libjpeg convention, i.e. the samples exactly as
//     the JPEG encoder stored them. Adobe APP14 files store inverted CMYK
//     (0 means full ink), and that polarity is preserved by every backend.
//     image/jpeg normalizes Adobe polarity, so the stdlib backend converts it
//     back; callers see identical sample semantics regardless of which backend
//     produced the raster.
//   - DecodeConfig metadata (SawAdobeMarker, AdobeTransform, InputComponents,
//     ...) is consistent across backends.
//
// Cancellation: BackendDjpeg checks ctx cooperatively while parsing, reading
// scan data, decoding MCU rows and rendering scanlines, so cancelled calls stop
// in-flight decoding promptly without leaving background work behind.
// BackendStdlib wraps Go's non-interruptible image/jpeg; when a cancellable
// context is used with a non-cooperative backend, the input is buffered (reads
// stop as soon as the context is done), the decode runs on a separate goroutine
// and a cancelled call returns ctx.Err() immediately. In all cases the caller's
// reader is never touched after the call returns.
//
// PDF specific post-processing (DeviceCMYK to RGB conversion, /Decode arrays,
// ICC tone curves) is intentionally out of scope; it belongs to the caller.
package codec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
	"time"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/internal/portable"
)

// Backend names a JPEG decoding implementation.
type Backend string

const (
	// BackendDjpeg is the pure-Go libjpeg port (the djpeg-go root package).
	BackendDjpeg Backend = "djpeg"
	// BackendStdlib wraps Go's image/jpeg.
	BackendStdlib Backend = "stdlib"
)

var (
	// ErrInvalidConfig is wrapped by errors NewDecoder returns for a bad Config.
	ErrInvalidConfig = errors.New("codec: invalid config")
	// ErrInputTooLarge is returned when the input exceeds Config.MaxInputBytes.
	// It also matches djpeg.ErrMemoryLimit.
	ErrInputTooLarge = fmt.Errorf("codec: input too large: %w", djpeg.ErrMemoryLimit)
)

// Result is a decoded raster together with the backend that produced it.
type Result struct {
	Raster  *djpeg.Raster
	Backend Backend
}

// ConfigResult is decoded metadata together with the backend that produced it.
type ConfigResult struct {
	Config  djpeg.Config
	Backend Backend
}

// Decoder decodes JPEG data into normalized rasters.
//
// Per-call opts are appended after Config.Options, so they override the
// configured defaults. Implementations are safe for concurrent use.
//
// DecodeRaster and DecodeConfig are shorthands for the Context variants with
// context.Background().
type Decoder interface {
	DecodeRaster(r io.Reader, opts ...djpeg.Option) (*djpeg.Raster, error)
	DecodeConfig(r io.Reader, opts ...djpeg.Option) (djpeg.Config, error)

	DecodeRasterContext(ctx context.Context, r io.Reader, opts ...djpeg.Option) (*Result, error)
	DecodeConfigContext(ctx context.Context, r io.Reader, opts ...djpeg.Option) (*ConfigResult, error)
}

// Config selects and configures the decoding strategy.
type Config struct {
	// Backends is the ordered list of backends to try. One entry decodes with
	// that backend only; several entries form a fallback chain that tries each
	// backend in order and returns the first success. It must not be empty,
	// contain unknown backends or duplicates.
	Backends []Backend

	// Options are default djpeg options applied to every call; per-call
	// options override them. BackendStdlib ignores pure quality options (IDCT,
	// upsampling, ...) and reports djpeg.ErrUnsupported for options it cannot
	// honor (scaling, quantization, raw output, ...), which makes a fallback
	// chain move on to the next backend.
	Options []djpeg.Option

	// MaxInputBytes caps the number of input bytes a call will read. Zero means
	// no limit. A larger input fails with ErrInputTooLarge. Setting a limit (or
	// using a fallback chain or a cancellable context) makes the decoder buffer
	// the input in memory.
	MaxInputBytes int64
}

// Validate reports whether the configuration is usable.
func (c Config) Validate() error {
	if len(c.Backends) == 0 {
		return fmt.Errorf("%w: no backends configured", ErrInvalidConfig)
	}
	seen := make(map[Backend]bool, len(c.Backends))
	for _, b := range c.Backends {
		if _, ok := backendFactories[b]; !ok {
			return fmt.Errorf("%w: unknown backend %q", ErrInvalidConfig, string(b))
		}
		if seen[b] {
			return fmt.Errorf("%w: duplicate backend %q", ErrInvalidConfig, string(b))
		}
		seen[b] = true
	}
	if c.MaxInputBytes < 0 {
		return fmt.Errorf("%w: negative MaxInputBytes %d", ErrInvalidConfig, c.MaxInputBytes)
	}
	return nil
}

// backendImpl is the minimal contract of one concrete backend.
type backendImpl interface {
	DecodeRaster(r io.Reader, opts ...djpeg.Option) (*djpeg.Raster, error)
	DecodeConfig(r io.Reader, opts ...djpeg.Option) (djpeg.Config, error)
}

// contextBackend is implemented by backends that check ctx cooperatively
// during decoding so cancelled calls abort in-flight work cleanly.
type contextBackend interface {
	DecodeRasterContext(ctx context.Context, r io.Reader, opts ...djpeg.Option) (*djpeg.Raster, error)
	DecodeConfigContext(ctx context.Context, r io.Reader, opts ...djpeg.Option) (djpeg.Config, error)
}

// configContextBackend is implemented by backends that can stream and cancel
// header-only DecodeConfig cooperatively even when full raster decode is
// non-cooperative.
type configContextBackend interface {
	DecodeConfigContext(ctx context.Context, r io.Reader, opts ...djpeg.Option) (djpeg.Config, error)
}

// bytesBackend is optionally implemented by backends that can consume an
// already-buffered input slice directly without copying it via io.ReadAll.
type bytesBackend interface {
	DecodeRasterBytes(ctx context.Context, data []byte, opts ...djpeg.Option) (*djpeg.Raster, error)
	DecodeConfigBytes(ctx context.Context, data []byte, opts ...djpeg.Option) (djpeg.Config, error)
}

// optionsBackend is optionally implemented by cooperative backends that accept
// a pre-resolved *djpeg.Options directly, avoiding repeated option merging.
type optionsBackend interface {
	DecodeRasterOptions(ctx context.Context, r io.Reader, opts *djpeg.Options) (*djpeg.Raster, error)
	DecodeConfigOptions(ctx context.Context, r io.Reader, opts *djpeg.Options) (djpeg.Config, error)
}

// backendFactories maps each known backend to its constructor. Supporting a
// new backend means adding an entry here and implementing backendImpl; neither
// Validate nor NewDecoder changes. The table is deliberately unexported so
// callers cannot attach backends the package does not vouch for.
var backendFactories = map[Backend]func(defaults []djpeg.Option) backendImpl{
	BackendDjpeg:  func(defaults []djpeg.Option) backendImpl { return &djpegDecoder{defaults: defaults} },
	BackendStdlib: func(defaults []djpeg.Option) backendImpl { return &stdlibDecoder{defaults: defaults} },
}

// NewDecoder builds a Decoder from cfg.
func NewDecoder(cfg Config) (Decoder, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	opts := append([]djpeg.Option(nil), cfg.Options...)
	d := &decoder{maxInput: cfg.MaxInputBytes, defaults: opts}
	for _, b := range cfg.Backends {
		d.names = append(d.names, b)
		d.impls = append(d.impls, backendFactories[b](opts))
	}
	return d, nil
}

// decoder is the Decoder implementation: a (possibly single entry) fallback
// chain plus context and input-limit handling.
type decoder struct {
	names    []Backend
	impls    []backendImpl
	defaults []djpeg.Option
	maxInput int64
}

var errNoImage = errors.New("codec: decoder returned no image")

func (d *decoder) DecodeRaster(r io.Reader, opts ...djpeg.Option) (*djpeg.Raster, error) {
	res, err := d.DecodeRasterContext(context.Background(), r, opts...)
	if err != nil {
		return nil, err
	}
	return res.Raster, nil
}

func (d *decoder) DecodeConfig(r io.Reader, opts ...djpeg.Option) (djpeg.Config, error) {
	res, err := d.DecodeConfigContext(context.Background(), r, opts...)
	if err != nil {
		return djpeg.Config{}, err
	}
	return res.Config, nil
}

func (d *decoder) adjustBufferedOptions(data []byte, resolved *djpeg.Options, opts []djpeg.Option, impl backendImpl) ([]djpeg.Option, error) {
	if len(data) == 0 || resolved.MaxMemoryBytes <= 0 {
		return opts, nil
	}
	if _, isBytes := impl.(bytesBackend); isBytes {
		return opts, nil
	}
	remaining := resolved.MaxMemoryBytes - int64(len(data))
	if remaining <= 0 {
		return nil, fmt.Errorf("%w: buffered input (%d bytes) leaves no memory budget under limit %d",
			djpeg.ErrMemoryLimit, len(data), resolved.MaxMemoryBytes)
	}
	return append(append([]djpeg.Option(nil), opts...), djpeg.WithMaxMemory(remaining)), nil
}

func (d *decoder) DecodeRasterContext(ctx context.Context, r io.Reader, opts ...djpeg.Option) (*Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	resolved := portable.ResolveOptions(portable.Merge(d.defaults, opts))
	effectiveCtx, stop := mergeContexts(ctx, resolved.Context)
	defer stop()
	if err := effectiveCtx.Err(); err != nil {
		return nil, fmt.Errorf("codec: %w", err)
	}
	if err := portable.ValidateOptions(&resolved); err != nil {
		return nil, err
	}
	if resolved.RawDataOut {
		allStdlib := len(d.names) > 0
		for _, name := range d.names {
			if name != BackendStdlib {
				allStdlib = false
				break
			}
		}
		if allStdlib {
			return nil, fmt.Errorf("%w: raw data output is not supported by the stdlib backend", djpeg.ErrUnsupported)
		}
		return nil, fmt.Errorf("%w: raw data output requires DecodeRawComponents or Decoder.ReadRawData", djpeg.ErrInvalidOption)
	}

	var res Result
	err := d.run(effectiveCtx, r, resolved.MaxMemoryBytes, false, func(data []byte, src func() io.Reader) error {
		return d.try(effectiveCtx, func(i int) error {
			var raster *djpeg.Raster
			var err error
			if ob, ok := d.impls[i].(optionsBackend); ok {
				callOpts := resolved
				callOpts.Context = effectiveCtx
				if len(data) > 0 && callOpts.MaxMemoryBytes > 0 {
					remaining := callOpts.MaxMemoryBytes - int64(len(data))
					if remaining <= 0 {
						return fmt.Errorf("%w: buffered input (%d bytes) leaves no memory budget under limit %d",
							djpeg.ErrMemoryLimit, len(data), callOpts.MaxMemoryBytes)
					}
					callOpts.MaxMemoryBytes = remaining
				}
				raster, err = ob.DecodeRasterOptions(effectiveCtx, src(), &callOpts)
			} else {
				callOpts, aerr := d.adjustBufferedOptions(data, &resolved, opts, d.impls[i])
				if aerr != nil {
					return aerr
				}
				if cb, ok := d.impls[i].(contextBackend); ok {
					raster, err = cb.DecodeRasterContext(effectiveCtx, src(), callOpts...)
				} else if bb, ok := d.impls[i].(bytesBackend); ok && data != nil {
					raster, err = runNonCooperative(effectiveCtx, callOpts, func(co []djpeg.Option) (*djpeg.Raster, error) {
						return bb.DecodeRasterBytes(effectiveCtx, data, co...)
					})
				} else {
					raster, err = runNonCooperative(effectiveCtx, callOpts, func(co []djpeg.Option) (*djpeg.Raster, error) {
						coWithCtx := append(append([]djpeg.Option(nil), co...), djpeg.WithContext(effectiveCtx))
						return d.impls[i].DecodeRaster(src(), coWithCtx...)
					})
				}
			}
			if err == nil && raster == nil {
				err = errNoImage
			}
			if err == nil {
				res = Result{Raster: raster, Backend: d.names[i]}
			}
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

func (d *decoder) DecodeConfigContext(ctx context.Context, r io.Reader, opts ...djpeg.Option) (*ConfigResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	resolved := portable.ResolveOptions(portable.Merge(d.defaults, opts))
	effectiveCtx, stop := mergeContexts(ctx, resolved.Context)
	defer stop()
	if err := effectiveCtx.Err(); err != nil {
		return nil, fmt.Errorf("codec: %w", err)
	}
	if err := portable.ValidateOptions(&resolved); err != nil {
		return nil, err
	}

	var res ConfigResult
	err := d.run(effectiveCtx, r, resolved.MaxMemoryBytes, true, func(data []byte, src func() io.Reader) error {
		return d.try(effectiveCtx, func(i int) error {
			var cfg djpeg.Config
			var err error
			if ob, ok := d.impls[i].(optionsBackend); ok {
				callOpts := resolved
				callOpts.Context = effectiveCtx
				if len(data) > 0 && callOpts.MaxMemoryBytes > 0 {
					remaining := callOpts.MaxMemoryBytes - int64(len(data))
					if remaining <= 0 {
						return fmt.Errorf("%w: buffered input (%d bytes) leaves no memory budget under limit %d",
							djpeg.ErrMemoryLimit, len(data), callOpts.MaxMemoryBytes)
					}
					callOpts.MaxMemoryBytes = remaining
				}
				cfg, err = ob.DecodeConfigOptions(effectiveCtx, src(), &callOpts)
			} else {
				callOpts, aerr := d.adjustBufferedOptions(data, &resolved, opts, d.impls[i])
				if aerr != nil {
					return aerr
				}
				if cb, ok := d.impls[i].(configContextBackend); ok && data == nil {
					cfg, err = cb.DecodeConfigContext(effectiveCtx, src(), callOpts...)
				} else if bb, ok := d.impls[i].(bytesBackend); ok && data != nil {
					cfg, err = bb.DecodeConfigBytes(effectiveCtx, data, callOpts...)
				} else if cb, ok := d.impls[i].(contextBackend); ok {
					cfg, err = cb.DecodeConfigContext(effectiveCtx, src(), callOpts...)
				} else {
					cfg, err = runNonCooperative(effectiveCtx, callOpts, func(co []djpeg.Option) (djpeg.Config, error) {
						coWithCtx := append(append([]djpeg.Option(nil), co...), djpeg.WithContext(effectiveCtx))
						return d.impls[i].DecodeConfig(src(), coWithCtx...)
					})
				}
			}
			if err == nil {
				res = ConfigResult{Config: cfg, Backend: d.names[i]}
			}
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// runNonCooperative executes a non-context-aware backend, offloading it to a
// goroutine only when ctx is cancellable. opts is cloned so caller reuse of the
// slice backing array after cancellation cannot race with the background call.
func runNonCooperative[T any](ctx context.Context, opts []djpeg.Option, fn func([]djpeg.Option) (T, error)) (T, error) {
	if ctx == nil || ctx.Done() == nil {
		return fn(opts)
	}
	optsCopy := append([]djpeg.Option(nil), opts...)
	type outcome struct {
		val T
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		v, err := fn(optsCopy)
		done <- outcome{val: v, err: err}
	}()
	select {
	case out := <-done:
		return out.val, out.err
	case <-ctx.Done():
		var zero T
		return zero, fmt.Errorf("codec: %w", ctx.Err())
	}
}

// try runs attempt for each backend in order until one succeeds. With a single
// backend its error is returned unchanged. Caller policy errors (memory limit,
// invalid options) fail immediately without falling back to another backend.
func (d *decoder) try(ctx context.Context, attempt func(i int) error) error {
	var errs []error
	for i := range d.impls {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("codec: %w", err)
		}
		err := attempt(i)
		if err == nil {
			return nil
		}
		if cerr := ctx.Err(); cerr != nil {
			return fmt.Errorf("codec: %w", cerr)
		}
		if errors.Is(err, djpeg.ErrMemoryLimit) || errors.Is(err, djpeg.ErrInvalidOption) {
			return err
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if len(d.impls) == 1 {
			return err
		}
		errs = append(errs, fmt.Errorf("backend %s: %w", d.names[i], err))
	}
	return fmt.Errorf("codec: all backends failed: %w", errors.Join(errs...))
}

// run prepares the input and executes fn. When buffering is required, data is
// non-nil and src returns a fresh reader over data for each backend attempt.
func (d *decoder) run(ctx context.Context, r io.Reader, maxMemory int64, configOnly bool, fn func(data []byte, src func() io.Reader) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("codec: %w", err)
	}
	if r == nil {
		return fmt.Errorf("%w: nil reader", djpeg.ErrInvalidJPEG)
	}
	cancellable := ctx.Done() != nil
	if len(d.impls) == 1 && d.maxInput == 0 && (d.allCooperative() || (configOnly && d.allConfigCooperative())) {
		// Single cooperative backend with no MaxInputBytes: stream directly
		// without buffering the entire input in memory.
		stream := r
		if cancellable {
			stream = ctxReader{ctx: ctx, r: r}
		}
		return fn(nil, func() io.Reader { return stream })
	}
	if len(d.impls) == 1 && d.maxInput == 0 && !cancellable {
		// Nothing needs the input twice: let the backend read it directly.
		return fn(nil, func() io.Reader { return r })
	}

	limit := d.maxInput
	limitFromMaxInput := limit > 0
	if maxMemory > 0 && (limit == 0 || maxMemory < limit) {
		limit = maxMemory
		limitFromMaxInput = false
	}

	data, err := readInput(ctx, r, limit, limitFromMaxInput)
	if err != nil {
		return err
	}
	return fn(data, func() io.Reader { return bytes.NewReader(data) })
}

func (d *decoder) allCooperative() bool {
	for _, impl := range d.impls {
		if _, ok := impl.(contextBackend); !ok {
			return false
		}
	}
	return len(d.impls) > 0
}

func (d *decoder) allConfigCooperative() bool {
	for _, impl := range d.impls {
		if _, ok := impl.(configContextBackend); !ok {
			return false
		}
	}
	return len(d.impls) > 0
}

// readInput buffers r, stopping when ctx is done or the limit is exceeded.
func readInput(ctx context.Context, r io.Reader, limit int64, limitFromMaxInput bool) ([]byte, error) {
	var src io.Reader = ctxReader{ctx: ctx, r: r}
	if limit > 0 && limit < math.MaxInt64 {
		src = io.LimitReader(src, limit+1)
	}
	data, err := io.ReadAll(src)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, fmt.Errorf("codec: %w", cerr)
		}
		return nil, fmt.Errorf("%w: read JPEG input: %w", djpeg.ErrInvalidJPEG, err)
	}
	if limit > 0 && int64(len(data)) > limit {
		if limitFromMaxInput {
			return nil, fmt.Errorf("%w (limit %d bytes)", ErrInputTooLarge, limit)
		}
		return nil, fmt.Errorf("%w: input exceeds max memory %d bytes", djpeg.ErrMemoryLimit, limit)
	}
	return data, nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(p)
	if cerr := c.ctx.Err(); cerr != nil {
		return n, cerr
	}
	return n, err
}

// mergeContexts combines two contexts so cancellation or expiry of either
// cancels the returned context while preserving the exact Err() value.
func mergeContexts(a, b context.Context) (context.Context, func()) {
	if a == nil {
		a = context.Background()
	}
	if b == nil || b.Done() == nil || a == b {
		return a, func() {}
	}
	if a.Done() == nil {
		return b, func() {}
	}
	if a.Err() != nil {
		return a, func() {}
	}
	if b.Err() != nil {
		return b, func() {}
	}
	m := &mergedContext{
		a:    a,
		b:    b,
		done: make(chan struct{}),
	}
	closeDone := func() { m.once.Do(func() { close(m.done) }) }
	stopA := context.AfterFunc(a, closeDone)
	stopB := context.AfterFunc(b, closeDone)
	return m, func() {
		stopA()
		stopB()
	}
}

type mergedContext struct {
	a, b context.Context
	done chan struct{}
	once sync.Once
}

func (m *mergedContext) Deadline() (time.Time, bool) {
	da, oka := m.a.Deadline()
	db, okb := m.b.Deadline()
	if !oka {
		return db, okb
	}
	if !okb {
		return da, true
	}
	if db.Before(da) {
		return db, true
	}
	return da, true
}

func (m *mergedContext) Done() <-chan struct{} { return m.done }

func (m *mergedContext) Err() error {
	if err := m.a.Err(); err != nil {
		return err
	}
	return m.b.Err()
}

func (m *mergedContext) Value(key any) any {
	if v := m.a.Value(key); v != nil {
		return v
	}
	return m.b.Value(key)
}
