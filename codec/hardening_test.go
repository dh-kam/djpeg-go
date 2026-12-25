package codec

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"sync/atomic"
	"testing"
	"time"

	djpeg "github.com/dh-kam/djpeg-go"
)

func TestFallbackDoesNotBypassMaxMemoryOrInvalidOptions(t *testing.T) {
	data := readTestFile(t, "random100/img_001.jpg")
	d, err := NewDecoder(Config{Backends: []Backend{BackendDjpeg, BackendStdlib}})
	if err != nil {
		t.Fatal(err)
	}
	// Memory limit enforced by BackendDjpeg must NOT fall back to BackendStdlib.
	if _, err := d.DecodeRaster(bytes.NewReader(data), djpeg.WithMaxMemory(1024)); !errors.Is(err, djpeg.ErrMemoryLimit) {
		t.Fatalf("fallback with tiny MaxMemory err = %v, want ErrMemoryLimit", err)
	}
	// Negative MaxMemory must return ErrInvalidOption directly without fallback.
	if _, err := d.DecodeRaster(bytes.NewReader(data), djpeg.WithMaxMemory(-1)); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("negative MaxMemory err = %v, want ErrInvalidOption", err)
	}
}

func TestStdlibEnforcesMaxMemoryAndRejectsBigGamut(t *testing.T) {
	std, err := NewDecoder(Config{Backends: []Backend{BackendStdlib}})
	if err != nil {
		t.Fatal(err)
	}
	data := readTestFile(t, "random100/img_001.jpg")
	if _, err := std.DecodeRaster(bytes.NewReader(data), djpeg.WithMaxMemory(1024)); !errors.Is(err, djpeg.ErrMemoryLimit) {
		t.Fatalf("stdlib MaxMemory err = %v, want ErrMemoryLimit", err)
	}
	bgycc := readTestFile(t, "behavior/bgycc_420.jpg")
	if _, err := std.DecodeRaster(bytes.NewReader(bgycc)); !errors.Is(err, djpeg.ErrUnsupported) {
		t.Fatalf("stdlib BG-YCC err = %v, want ErrUnsupported", err)
	}
}

func TestNilContextAndMaxInt64LimitDoNotPanic(t *testing.T) {
	data := readTestFile(t, "gray_8x8.jpg")
	d, err := NewDecoder(Config{Backends: []Backend{BackendDjpeg}, MaxInputBytes: math.MaxInt64})
	if err != nil {
		t.Fatal(err)
	}
	var nilCtx context.Context
	res, err := d.DecodeRasterContext(nilCtx, bytes.NewReader(data))
	if err != nil || res == nil || res.Raster == nil {
		t.Fatalf("nil ctx + MaxInt64 limit failed: res=%v err=%v", res, err)
	}
}

type failAfterReader struct {
	prefix []byte
	pos    int
	maxPos int
	failed bool
}

func (r *failAfterReader) Read(p []byte) (int, error) {
	if r.pos < len(r.prefix) {
		n := copy(p, r.prefix[r.pos:])
		r.pos += n
		return n, nil
	}
	if r.pos >= r.maxPos {
		r.failed = true
		return 0, errors.New("stream read too far into unbounded body")
	}
	n := len(p)
	if r.pos+n > r.maxPos {
		n = r.maxPos - r.pos
	}
	r.pos += n
	return n, nil
}

func TestStandaloneDjpegStreamsWithCancellableContextNoUnboundedReadAll(t *testing.T) {
	data := readTestFile(t, "gray_8x8.jpg")
	dec, err := NewDecoder(Config{
		Backends: []Backend{BackendDjpeg},
		Options:  []djpeg.Option{djpeg.WithMaxMemory(64 << 10)},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Append huge trailing data; DecodeConfigContext must stop at SOS without draining the stream.
	r := &failAfterReader{prefix: data, maxPos: len(data) + 128<<10}
	res, err := dec.DecodeConfigContext(ctx, r)
	if err != nil || res.Config.Width != 8 {
		t.Fatalf("DecodeConfigContext streamed err=%v res=%+v", err, res)
	}
	if r.failed {
		t.Fatal("DecodeConfigContext buffered past JPEG header on standalone BackendDjpeg")
	}

	// BackendStdlib with WithMaxMemory must cap input reading instead of unbounded io.ReadAll.
	std, _ := NewDecoder(Config{Backends: []Backend{BackendStdlib}})
	huge := io.MultiReader(bytes.NewReader(data), bytes.NewReader(make([]byte, 64<<10)))
	if _, err := std.DecodeConfig(huge, djpeg.WithMaxMemory(2048)); !errors.Is(err, djpeg.ErrMemoryLimit) {
		t.Fatalf("stdlib DecodeConfig over MaxMemory err = %v, want ErrMemoryLimit", err)
	}
}

func TestWithContextNotOverwrittenAndHonoredByStdlib(t *testing.T) {
	data := readTestFile(t, "random100/img_001.jpg")
	innerCtx, innerCancel := context.WithCancel(context.Background())
	innerCancel()
	outerCtx, outerCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer outerCancel()

	for _, backends := range [][]Backend{
		{BackendDjpeg},
		{BackendStdlib},
		{BackendStdlib, BackendDjpeg},
	} {
		dec, err := NewDecoder(Config{Backends: backends})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := dec.DecodeRasterContext(outerCtx, bytes.NewReader(data), djpeg.WithContext(innerCtx)); !errors.Is(err, context.Canceled) {
			t.Fatalf("%v: inner cancelled WithContext was ignored/overwritten: err=%v", backends, err)
		}
	}
}

func TestMixedChainDjpegCancelHasNoCallbackAfterReturn(t *testing.T) {
	data := readTestFile(t, "random100/img_001.jpg")
	dec, err := NewDecoder(Config{Backends: []Backend{BackendDjpeg, BackendStdlib}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var returned atomic.Bool
	var raced atomic.Bool
	_, err = dec.DecodeRasterContext(ctx, bytes.NewReader(data), djpeg.WithProgressMonitor(func(p djpeg.Progress) {
		if returned.Load() {
			raced.Store(true)
		}
		if p.PassCounter >= 8 {
			cancel()
		}
	}))
	returned.Store(true)
	cancel()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	time.Sleep(20 * time.Millisecond)
	if raced.Load() {
		t.Fatal("progress callback invoked after DecodeRasterContext returned")
	}
}

func TestStdlibRejectsConflictingAdobeColorSpaceAndFallbackMatchesDjpeg(t *testing.T) {
	cases := map[string][]byte{
		"4comp_adobe_t0_ids1234": adobeCMYK(t, 0, [4]byte{1, 2, 3, 4}),
		"4comp_adobe_t2_idsCMYK": adobeCMYK(t, 2, [4]byte{'C', 'M', 'Y', 'K'}),
	}
	std, _ := NewDecoder(Config{Backends: []Backend{BackendStdlib}})
	chain, _ := NewDecoder(Config{Backends: []Backend{BackendStdlib, BackendDjpeg}})
	ref, _ := NewDecoder(Config{Backends: []Backend{BackendDjpeg}})

	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := std.DecodeRaster(bytes.NewReader(data)); !errors.Is(err, djpeg.ErrUnsupported) {
				t.Fatalf("stdlib err = %v, want ErrUnsupported", err)
			}
			res, err := chain.DecodeRasterContext(context.Background(), bytes.NewReader(data))
			if err != nil || res.Backend != BackendDjpeg {
				t.Fatalf("chain = (%+v, %v), want fallback to BackendDjpeg", res, err)
			}
			want, err := ref.DecodeRaster(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if !rastersEqual(res.Raster, want) {
				t.Fatal("fallback raster differs from BackendDjpeg")
			}
		})
	}
}

func TestStdlibRejectsInvalidOptionsAsErrInvalidOption(t *testing.T) {
	data := readTestFile(t, "gray_8x8.jpg")
	chain, _ := NewDecoder(Config{Backends: []Backend{BackendStdlib, BackendDjpeg}})
	for name, opt := range map[string]djpeg.Option{
		"bad_idct":  djpeg.WithIDCT(djpeg.IDCTMethod(99)),
		"nan_gamma": djpeg.WithOutputGamma(math.NaN()),
		"bad_color": djpeg.WithQuantizeColors(1),
	} {
		if _, err := chain.DecodeRaster(bytes.NewReader(data), opt); !errors.Is(err, djpeg.ErrInvalidOption) {
			t.Errorf("%s: err = %v, want ErrInvalidOption", name, err)
		}
	}
}
