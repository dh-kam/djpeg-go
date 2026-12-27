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
	"github.com/dh-kam/djpeg-go/internal/portable"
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

	// BackendStdlib DecodeConfig streams up to SOS without draining trailing data
	// and enforces WithMaxMemory on header bytes before SOS; DecodeRaster still
	// caps full input reading.
	std, _ := NewDecoder(Config{Backends: []Backend{BackendStdlib}})
	rStd := &failAfterReader{prefix: data, maxPos: len(data) + 128<<10}
	if cfgRes, err := std.DecodeConfigContext(ctx, rStd); err != nil || cfgRes.Config.Width != 8 {
		t.Fatalf("stdlib DecodeConfigContext streamed err=%v res=%+v", err, cfgRes)
	}
	if rStd.failed {
		t.Fatal("stdlib DecodeConfigContext buffered past JPEG header")
	}
	bigHeader := append([]byte{0xFF, 0xD8, 0xFF, 0xFE, 0x10, 0x02}, make([]byte, 0x1000)...)
	bigHeader = append(bigHeader, data[2:]...)
	if _, err := std.DecodeConfig(bytes.NewReader(bigHeader), djpeg.WithMaxMemory(2048)); !errors.Is(err, djpeg.ErrMemoryLimit) {
		t.Fatalf("stdlib DecodeConfig huge pre-SOS header err = %v, want ErrMemoryLimit", err)
	}
	huge := io.MultiReader(bytes.NewReader(data), bytes.NewReader(make([]byte, 64<<10)))
	if _, err := std.DecodeRaster(huge, djpeg.WithMaxMemory(2048)); !errors.Is(err, djpeg.ErrMemoryLimit) {
		t.Fatalf("stdlib DecodeRaster over MaxMemory err = %v, want ErrMemoryLimit", err)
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

type panicOnReadReader struct{}

func (panicOnReadReader) Read([]byte) (int, error) {
	panic("reader must not be read when options are invalid")
}

func TestHardeningAdversarialCodecMemoryAccountingAndStdlibPeak(t *testing.T) {
	// [H3] Invalid options must fail BEFORE buffering input in codec.run.
	chain, err := NewDecoder(Config{Backends: []Backend{BackendDjpeg, BackendStdlib}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chain.DecodeRaster(panicOnReadReader{}, djpeg.WithMaxMemory(-1)); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("negative MaxMemory on chain err = %v, want ErrInvalidOption", err)
	}
	if _, err := chain.DecodeConfig(panicOnReadReader{}, djpeg.WithMaxMemory(-1)); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("negative MaxMemory DecodeConfig on chain err = %v, want ErrInvalidOption", err)
	}

	// [H3] estimateStdlibPeakBytes must account for MCU padding and [64]int32 progCoeffs
	// on thin/tall progressive JPEGs (1x65500 h=4,v=2 -> ~30 MiB actual, NOT 768 KiB).
	thinProg := []byte{
		0xFF, 0xD8,
		0xFF, 0xC2, 0x00, 17, 8, 0xFF, 0xDC, 0x00, 0x01, 3,
		1, 0x42, 0, 2, 0x42, 0, 3, 0x42, 0,
		0xFF, 0xDA, 0x00, 8, 1, 1, 0, 0, 0, 0,
		0xFF, 0xD9,
	}
	info, err := portable.Scan(thinProg)
	if err != nil {
		t.Fatalf("Scan thinProg: %v", err)
	}
	est, ok := estimateStdlibPeakBytes(info, djpeg.PixelFormatRGB24, int64(len(thinProg)))
	if !ok || est < 25<<20 {
		t.Fatalf("thin 1x65500 progressive estimate = %d (ok=%v), want >= 25 MiB", est, ok)
	}

	// [H3] Fallback chain deducts buffered input bytes from BackendDjpeg's MaxMemoryBytes.
	data := readTestFile(t, "random100/img_001.jpg")
	// Limit equal to len(data) leaves 0 bytes for BackendDjpeg after buffering input.
	if _, err := chain.DecodeRaster(bytes.NewReader(data), djpeg.WithMaxMemory(int64(len(data)))); !errors.Is(err, djpeg.ErrMemoryLimit) {
		t.Fatalf("chain with MaxMemory == len(data) err = %v, want ErrMemoryLimit", err)
	}
	// Round-2: DecodeConfigContext also deducts buffered input bytes for BackendDjpeg.
	if _, err := chain.DecodeConfig(bytes.NewReader(data), djpeg.WithMaxMemory(int64(len(data)))); !errors.Is(err, djpeg.ErrMemoryLimit) {
		t.Fatalf("chain DecodeConfig with MaxMemory == len(data) err = %v, want ErrMemoryLimit", err)
	}
	// Round-2: RawDataOut is rejected before reading/buffering input.
	if _, err := chain.DecodeRaster(panicOnReadReader{}, djpeg.WithRawDataOutput()); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("chain DecodeRaster with RawDataOut err = %v, want ErrInvalidOption", err)
	}
	stdOnly, _ := NewDecoder(Config{Backends: []Backend{BackendStdlib}})
	if _, err := stdOnly.DecodeRaster(panicOnReadReader{}, djpeg.WithRawDataOutput()); !errors.Is(err, djpeg.ErrUnsupported) {
		t.Fatalf("stdlib DecodeRaster with RawDataOut err = %v, want ErrUnsupported", err)
	}
}
