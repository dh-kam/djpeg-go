package codec_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/codec"
)

func ExampleNewDecoder() {
	data, err := os.ReadFile("../tests/testdata/gray_8x8.jpg")
	if err != nil {
		return
	}

	dec, err := codec.NewDecoder(codec.Config{
		// Try the pure-Go libjpeg port first, then Go's image/jpeg.
		Backends:      []codec.Backend{codec.BackendDjpeg, codec.BackendStdlib},
		MaxInputBytes: 64 << 20,
	})
	if err != nil {
		return
	}

	res, err := dec.DecodeRasterContext(context.Background(), bytes.NewReader(data))
	if err != nil {
		return
	}
	fmt.Println(res.Backend, res.Raster.Rect.Dx(), res.Raster.Rect.Dy(), res.Raster.Format)
	// Output: djpeg 8 8 gray8
}

func ExampleDecoder_fallback() {
	data, err := os.ReadFile("../tests/testdata/gray_8x8.jpg")
	if err != nil {
		return
	}
	dec, _ := codec.NewDecoder(codec.Config{
		Backends: []codec.Backend{codec.BackendStdlib, codec.BackendDjpeg},
	})

	// image/jpeg cannot scale, so the chain falls back to the djpeg backend.
	res, err := dec.DecodeRasterContext(context.Background(), bytes.NewReader(data), djpeg.WithScale(1, 2))
	if err != nil {
		return
	}
	fmt.Println(res.Backend, res.Raster.Rect.Dx(), res.Raster.Rect.Dy())
	// Output: djpeg 4 4
}

func ExampleDecoder_DecodeConfigContext() {
	data, err := os.ReadFile("../tests/testdata/gray_8x8.jpg")
	if err != nil {
		return
	}
	dec, _ := codec.NewDecoder(codec.Config{Backends: []codec.Backend{codec.BackendDjpeg}})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := dec.DecodeConfigContext(ctx, bytes.NewReader(data))
	if err != nil {
		return
	}
	fmt.Println(res.Config.Width, res.Config.Height, res.Config.InputComponents)
	// Output: 8 8 1
}

func ExampleErrInputTooLarge() {
	data, err := os.ReadFile("../tests/testdata/gray_8x8.jpg")
	if err != nil {
		return
	}
	dec, _ := codec.NewDecoder(codec.Config{
		Backends:      []codec.Backend{codec.BackendDjpeg},
		MaxInputBytes: 16,
	})
	_, err = dec.DecodeRaster(bytes.NewReader(data))
	fmt.Println(errors.Is(err, codec.ErrInputTooLarge), errors.Is(err, djpeg.ErrMemoryLimit))
	// Output: true true
}
