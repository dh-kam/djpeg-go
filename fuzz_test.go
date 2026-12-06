package djpeg_test

import (
	"bytes"
	"os"
	"testing"

	djpeg "github.com/dh-kam/djpeg-go"
)

func FuzzDecodeRasterPublicAPI(f *testing.F) {
	for _, rel := range []string{
		"tests/testdata/gray_8x8.jpg",
		"tests/testdata/test_420.jpg",
		"tests/testdata/behavior/prog_420.jpg",
		"tests/testdata/behavior/arith_420.jpg",
		"tests/testdata/behavior/bgycc_420.jpg",
		"tests/testdata/behavior/cmyk_pillow.jpg",
		"tests/testdata/behavior/restart_420_r3.jpg",
	} {
		if data, err := os.ReadFile(rel); err == nil {
			f.Add(data, uint8(0))
		}
	}
	f.Add([]byte{0xFF, 0xD8, 0xFF, 0xD9}, uint8(1))

	f.Fuzz(func(t *testing.T, data []byte, mode uint8) {
		opts := []djpeg.Option{
			djpeg.WithMaxMemory(1 << 20),
			djpeg.WithSavedMarkers(djpeg.MarkerCOM, 256),
		}
		switch mode % 6 {
		case 1:
			opts = append(opts, djpeg.WithScale(1, 2))
		case 2:
			opts = append(opts, djpeg.WithGrayscaleOutput())
		case 3:
			opts = append(opts, djpeg.WithRGBOutput())
		case 4:
			opts = append(opts, djpeg.WithCompatibility(djpeg.CompatibilityLibjpegTurbo))
		case 5:
			opts = append(opts, djpeg.WithFast())
		}
		_, _ = djpeg.DecodeRaster(bytes.NewReader(data), opts...)
	})
}
