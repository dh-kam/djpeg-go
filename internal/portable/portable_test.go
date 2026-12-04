package portable

import (
	"bytes"
	"errors"
	"testing"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/internal/testutil"
)

func TestScanErrors(t *testing.T) {
	for name, data := range map[string][]byte{
		"empty":        nil,
		"no soi":       []byte("hello world"),
		"truncated":    {0xff, 0xd8, 0xff, 0xe0, 0x00},
		"eoi first":    {0xff, 0xd8, 0xff, 0xd9},
		"bad length":   {0xff, 0xd8, 0xff, 0xe0, 0x00, 0x01},
		"sos no frame": {0xff, 0xd8, 0xff, 0xda, 0x00, 0x02},
	} {
		if _, err := Scan(data); !errors.Is(err, djpeg.ErrInvalidJPEG) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestScanMetadata(t *testing.T) {
	info, err := Scan(testutil.ReadTestdata(t, "random100/img_001.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Width != 138 || info.Height != 443 || len(info.Components) != 3 || info.maxH != 2 || info.maxV != 2 {
		t.Fatalf("%+v", info)
	}
	if !info.baseline || info.progressive || info.Arithmetic {
		t.Fatalf("mode flags %+v", info)
	}
}

func TestScanAdobe(t *testing.T) {
	info, err := Scan(testutil.AdobeCMYKJPEG(t, 2, [4]byte{1, 2, 3, 4}))
	if err != nil {
		t.Fatal(err)
	}
	if !info.SawAdobe || info.adobeTransform != 2 || len(info.Components) != 4 {
		t.Fatalf("%+v", info)
	}
	if cs := info.inputColorSpace(); cs != djpeg.ColorSpaceYCCK {
		t.Fatalf("input color space = %s", cs)
	}
}

func TestPlanFormatRejectsUnsupportedOptions(t *testing.T) {
	info, _ := Scan(testutil.ReadTestdata(t, "random100/img_001.jpg"))
	for name, opt := range map[string]djpeg.Option{
		"scale":    djpeg.WithScale(1, 2),
		"quantize": djpeg.WithQuantizeColors(8),
		"raw":      djpeg.WithRawDataOutput(),
		"cmyk out": djpeg.WithOutputColorSpace(djpeg.ColorSpaceCMYK),
	} {
		o := ResolveOptions([]djpeg.Option{opt})
		if _, err := info.PlanFormat(&o); !errors.Is(err, djpeg.ErrUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
	o := ResolveOptions([]djpeg.Option{djpeg.WithIDCT(djpeg.IDCTFloat), djpeg.WithScale(1, 1)})
	if f, err := info.PlanFormat(&o); err != nil || f != djpeg.PixelFormatRGB24 {
		t.Errorf("quality options must be ignored: %v %v", f, err)
	}
}

func TestParsePNM(t *testing.T) {
	r, err := ParsePNM([]byte("P6\n# c\n2 1\n255\n\x01\x02\x03\x04\x05\x06"))
	if err != nil || r.Format != djpeg.PixelFormatRGB24 || !bytes.Equal(r.Pix, []byte{1, 2, 3, 4, 5, 6}) {
		t.Fatalf("%v %v", r, err)
	}
	// A leading sample byte equal to whitespace must not be swallowed.
	r, err = ParsePNM([]byte("P5 1 1 255\n\x0a"))
	if err != nil || r.Pix[0] != 0x0a {
		t.Fatalf("%v %v", r, err)
	}
	for _, bad := range []string{"", "P7\n1 1\n255\n\x00", "P5\n0 1\n255\n", "P5\n1 1\n255", "P5\n99999 99999\n255\n"} {
		if _, err := ParsePNM([]byte(bad)); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

func TestConvertRasterGrayRGB(t *testing.T) {
	g := djpeg.NewRaster(2, 1, djpeg.PixelFormatGray8)
	g.Pix[0], g.Pix[1] = 10, 200
	rgb, err := ConvertRaster(g, djpeg.PixelFormatRGB24)
	if err != nil || !bytes.Equal(rgb.Pix, []byte{10, 10, 10, 200, 200, 200}) {
		t.Fatalf("%v %v", rgb, err)
	}
	back, err := ConvertRaster(rgb, djpeg.PixelFormatGray8)
	if err != nil || !bytes.Equal(back.Pix, []byte{10, 200}) {
		t.Fatalf("%v %v", back, err)
	}
	if _, err := ConvertRaster(g, djpeg.PixelFormatCMYK32); !errors.Is(err, djpeg.ErrUnsupported) {
		t.Fatalf("err = %v", err)
	}
}
