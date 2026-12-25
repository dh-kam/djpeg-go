package codec

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	djpeg "github.com/dh-kam/djpeg-go"
)

func TestResultReportsBackend(t *testing.T) {
	data := readTestFile(t, "random100/img_001.jpg")
	ctx := context.Background()

	d, _ := NewDecoder(Config{Backends: []Backend{BackendStdlib, BackendDjpeg}})
	res, err := d.DecodeRasterContext(ctx, bytes.NewReader(data))
	if err != nil || res.Backend != BackendStdlib || res.Raster == nil {
		t.Fatalf("plain decode: %+v %v", res, err)
	}
	// stdlib cannot scale, so djpeg must be reported.
	res, err = d.DecodeRasterContext(ctx, bytes.NewReader(data), djpeg.WithScale(1, 2))
	if err != nil || res.Backend != BackendDjpeg {
		t.Fatalf("fallback decode: %+v %v", res, err)
	}
	cres, err := d.DecodeConfigContext(ctx, bytes.NewReader(data), djpeg.WithScale(1, 2))
	if err != nil || cres.Backend != BackendDjpeg || cres.Config.Width == 0 {
		t.Fatalf("fallback config: %+v %v", cres, err)
	}
}

func TestSingleBackendErrorIsUnwrapped(t *testing.T) {
	d, _ := NewDecoder(Config{Backends: []Backend{BackendStdlib}})
	_, err := d.DecodeRaster(bytes.NewReader(readTestFile(t, "random100/img_001.jpg")), djpeg.WithScale(1, 2))
	if !errors.Is(err, djpeg.ErrUnsupported) || strings.Contains(err.Error(), "all backends failed") {
		t.Fatalf("err = %v", err)
	}
}

func TestMaxInputBytes(t *testing.T) {
	data := readTestFile(t, "random100/img_001.jpg")
	for _, backends := range [][]Backend{{BackendDjpeg}, {BackendStdlib, BackendDjpeg}} {
		d, err := NewDecoder(Config{Backends: backends, MaxInputBytes: int64(len(data)) - 1})
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.DecodeRaster(bytes.NewReader(data))
		if !errors.Is(err, ErrInputTooLarge) || !errors.Is(err, djpeg.ErrMemoryLimit) {
			t.Fatalf("%v: err = %v", backends, err)
		}
		if _, err := d.DecodeConfig(bytes.NewReader(data)); !errors.Is(err, ErrInputTooLarge) {
			t.Fatalf("%v: config err = %v", backends, err)
		}
		// Exactly at the limit is fine.
		d, _ = NewDecoder(Config{Backends: backends, MaxInputBytes: int64(len(data))})
		if _, err := d.DecodeRaster(bytes.NewReader(data)); err != nil {
			t.Fatalf("%v: at limit: %v", backends, err)
		}
	}
	if _, err := NewDecoder(Config{Backends: []Backend{BackendDjpeg}, MaxInputBytes: -1}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("negative limit: %v", err)
	}
}

func TestContextCancelledBeforeStart(t *testing.T) {
	data := readTestFile(t, "random100/img_001.jpg")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, backends := range [][]Backend{{BackendDjpeg}, {BackendStdlib, BackendDjpeg}} {
		d, _ := NewDecoder(Config{Backends: backends})
		if _, err := d.DecodeRasterContext(ctx, bytes.NewReader(data)); !errors.Is(err, context.Canceled) {
			t.Fatalf("%v: raster err = %v", backends, err)
		}
		if _, err := d.DecodeConfigContext(ctx, bytes.NewReader(data)); !errors.Is(err, context.Canceled) {
			t.Fatalf("%v: config err = %v", backends, err)
		}
	}
}

// blockingReader blocks in Read until released.
type blockingReader struct {
	release chan struct{}
	started chan struct{}
	once    sync.Once
}

func (b *blockingReader) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	<-b.release
	return 0, io.EOF
}

func TestContextCancelDuringRead(t *testing.T) {
	d, _ := NewDecoder(Config{Backends: []Backend{BackendDjpeg}})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	br := &blockingReader{release: make(chan struct{}), started: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		_, err := d.DecodeRasterContext(ctx, br)
		done <- err
	}()
	<-br.started
	// The read itself cannot be interrupted, but once it returns the call must
	// report the expired context rather than a decode error.
	time.Sleep(60 * time.Millisecond)
	close(br.release)
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("decode did not return")
	}
}

func TestContextCancelDuringDecode(t *testing.T) {
	// A stub backend that never finishes until released: the facade must
	// return as soon as the context is done.
	release := make(chan struct{})
	stuck := &stuckDecoder{release: release}
	d := &decoder{names: []Backend{"stuck"}, impls: []backendImpl{stuck}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := d.DecodeRasterContext(ctx, strings.NewReader("data"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("did not return promptly")
	}
	close(release) // let the abandoned goroutine finish
}

type stuckDecoder struct{ release chan struct{} }

func (s *stuckDecoder) DecodeRaster(io.Reader, ...djpeg.Option) (*djpeg.Raster, error) {
	<-s.release
	return djpeg.NewRaster(1, 1, djpeg.PixelFormatGray8), nil
}

func (s *stuckDecoder) DecodeConfig(io.Reader, ...djpeg.Option) (djpeg.Config, error) {
	<-s.release
	return djpeg.Config{}, nil
}

func TestLiveContextDecodes(t *testing.T) {
	data := readTestFile(t, "random100/img_001.jpg")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	d, _ := NewDecoder(Config{Backends: []Backend{BackendDjpeg}})
	res, err := d.DecodeRasterContext(ctx, bytes.NewReader(data))
	if err != nil || res.Backend != BackendDjpeg || res.Raster.Rect.Dx() != 138 {
		t.Fatalf("%+v %v", res, err)
	}
	// Garbage still produces a decode error, not a context error.
	if _, err := d.DecodeRasterContext(ctx, strings.NewReader("garbage")); err == nil || errors.Is(err, context.Canceled) {
		t.Fatalf("garbage err = %v", err)
	}
}

func TestNilReader(t *testing.T) {
	d, _ := NewDecoder(Config{Backends: []Backend{BackendDjpeg}})
	if _, err := d.DecodeRaster(nil); !errors.Is(err, djpeg.ErrInvalidJPEG) {
		t.Fatalf("nil reader: %v", err)
	}
}

func TestConcurrentDecode(t *testing.T) {
	inputs := [][]byte{
		readTestFile(t, "random100/img_001.jpg"),
		readTestFile(t, "random100/img_004.jpg"),
		readTestFile(t, "gray_8x8.jpg"),
		adobeCMYK(t, 2, [4]byte{1, 2, 3, 4}),
	}
	d, _ := NewDecoder(Config{Backends: []Backend{BackendDjpeg, BackendStdlib}, MaxInputBytes: 1 << 20})
	want := make([]*djpeg.Raster, len(inputs))
	for i, in := range inputs {
		r, err := d.DecodeRaster(bytes.NewReader(in))
		if err != nil {
			t.Fatal(err)
		}
		want[i] = r
	}
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			for n := 0; n < 10; n++ {
				i := (g + n) % len(inputs)
				res, err := d.DecodeRasterContext(ctx, bytes.NewReader(inputs[i]))
				if err != nil {
					t.Errorf("goroutine %d: %v", g, err)
					return
				}
				if !rastersEqual(res.Raster, want[i]) {
					t.Errorf("goroutine %d input %d: raster differs", g, i)
					return
				}
				if _, err := d.DecodeConfigContext(ctx, bytes.NewReader(inputs[i])); err != nil {
					t.Errorf("goroutine %d config: %v", g, err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestCooperativeCancelStopsDjpegWithoutFallback(t *testing.T) {
	data := readTestFile(t, "random100/img_001.jpg")
	for _, backends := range [][]Backend{
		{BackendDjpeg},
		{BackendDjpeg, BackendStdlib},
	} {
		d, err := NewDecoder(Config{Backends: backends})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		var lastRow int64
		_, err = d.DecodeRasterContext(ctx, bytes.NewReader(data), djpeg.WithProgressMonitor(func(p djpeg.Progress) {
			lastRow = p.PassCounter
			if p.PassCounter >= 16 {
				cancel()
			}
		}))
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("%v: err = %v, want context.Canceled", backends, err)
		}
		// Ensure cooperative cancellation stopped early rather than running all 443 rows.
		if lastRow > 64 {
			t.Fatalf("%v: expected early abort, reached row %d", backends, lastRow)
		}
	}
}
