package codec

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"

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
