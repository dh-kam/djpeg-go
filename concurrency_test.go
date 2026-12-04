package djpeg_test

import (
	"bytes"
	"sync"
	"testing"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/internal/testutil"
)

// The one-shot functions share no mutable state, so concurrent use must give
// identical results (run with -race).
func TestConcurrentOneShotDecode(t *testing.T) {
	inputs := [][]byte{
		testutil.ReadTestdata(t, "random100/img_001.jpg"),
		testutil.ReadTestdata(t, "random100/img_004.jpg"),
		testutil.ReadTestdata(t, "gray_8x8.jpg"),
	}
	opts := [][]djpeg.Option{
		nil,
		{djpeg.WithCompatibility(djpeg.CompatibilityPopplerPDF)},
		{djpeg.WithScale(1, 2)},
	}
	type key struct{ in, opt int }
	want := map[key]*djpeg.Raster{}
	for i, in := range inputs {
		for j, o := range opts {
			r, err := djpeg.DecodeRaster(bytes.NewReader(in), o...)
			if err != nil {
				t.Fatal(err)
			}
			want[key{i, j}] = r
		}
	}

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for n := 0; n < 12; n++ {
				k := key{(g + n) % len(inputs), (g + 2*n) % len(opts)}
				got, err := djpeg.DecodeRaster(bytes.NewReader(inputs[k.in]), opts[k.opt]...)
				if err != nil {
					t.Errorf("goroutine %d: %v", g, err)
					return
				}
				w := want[k]
				if got.Format != w.Format || got.Rect != w.Rect || !bytes.Equal(got.Pix, w.Pix) {
					t.Errorf("goroutine %d %+v: raster differs", g, k)
					return
				}
				if _, err := djpeg.DecodeRasterConfig(bytes.NewReader(inputs[k.in]), opts[k.opt]...); err != nil {
					t.Errorf("goroutine %d config: %v", g, err)
					return
				}
				if _, err := djpeg.Decode(bytes.NewReader(inputs[k.in])); err != nil {
					t.Errorf("goroutine %d Decode: %v", g, err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
