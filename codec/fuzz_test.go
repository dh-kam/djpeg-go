package codec

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	djpeg "github.com/dh-kam/djpeg-go"
)

func FuzzCodecFallbackChain(f *testing.F) {
	for _, rel := range []string{
		"gray_8x8.jpg",
		"behavior/prog_420.jpg",
		"behavior/arith_420.jpg",
		"behavior/bgycc_420.jpg",
		"behavior/cmyk_pillow.jpg",
	} {
		if data, err := os.ReadFile(filepath.Join("..", "tests", "testdata", rel)); err == nil {
			f.Add(data)
		}
	}
	f.Add([]byte{0xFF, 0xD8, 0xFF, 0xD9})

	dec, err := NewDecoder(Config{
		Backends:      []Backend{BackendStdlib, BackendDjpeg},
		MaxInputBytes: 256 << 10,
		Options:       []djpeg.Option{djpeg.WithMaxMemory(1 << 20)},
	})
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = dec.DecodeConfig(bytes.NewReader(data))
		_, _ = dec.DecodeRaster(bytes.NewReader(data))
	})
}
