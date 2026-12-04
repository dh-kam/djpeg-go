package codec

import (
	"bytes"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/internal/testutil"
)

// ---- helpers ---------------------------------------------------------------

func readTestFile(t *testing.T, rel string) []byte { return testutil.ReadTestdata(t, rel) }

func adobeCMYK(t *testing.T, transform byte, ids [4]byte) []byte {
	return testutil.AdobeCMYKJPEG(t, transform, ids)
}

func rastersEqual(a, b *djpeg.Raster) bool {
	return a.Format == b.Format && a.Rect == b.Rect && a.Stride == b.Stride && bytes.Equal(a.Pix, b.Pix)
}

func meanAbsDiff(a, b *djpeg.Raster) float64 {
	var sum float64
	for i := range a.Pix {
		d := int(a.Pix[i]) - int(b.Pix[i])
		if d < 0 {
			d = -d
		}
		sum += float64(d)
	}
	return sum / float64(len(a.Pix))
}

// ---- config & factory ------------------------------------------------------

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		ok   bool
	}{
		{"empty", Config{}, false},
		{"unknown", Config{Backends: []Backend{"turbo"}}, false},
		{"duplicate", Config{Backends: []Backend{BackendDjpeg, BackendStdlib, BackendDjpeg}}, false},
		{"imagemagick not exposed", Config{Backends: []Backend{"imagemagick"}}, false},
		{"single", Config{Backends: []Backend{BackendDjpeg}}, true},
		{"all", Config{Backends: []Backend{BackendStdlib, BackendDjpeg}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if tt.ok != (err == nil) {
				t.Fatalf("Validate() = %v, want ok=%v", err, tt.ok)
			}
			if !tt.ok && !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("error %v does not wrap ErrInvalidConfig", err)
			}
			d, nerr := NewDecoder(tt.cfg)
			if tt.ok && (nerr != nil || d == nil) {
				t.Fatalf("NewDecoder = %v, %v", d, nerr)
			}
			if !tt.ok && (nerr == nil || d != nil) {
				t.Fatalf("NewDecoder = %v, %v; want error", d, nerr)
			}
		})
	}
}

func TestNewDecoderBackendOrder(t *testing.T) {
	d, _ := NewDecoder(Config{Backends: []Backend{BackendDjpeg}})
	dd := d.(*decoder)
	if _, ok := dd.impls[0].(*djpegDecoder); !ok || len(dd.impls) != 1 {
		t.Fatalf("djpeg => %#v", dd.impls)
	}
	d, _ = NewDecoder(Config{Backends: []Backend{BackendStdlib, BackendDjpeg}})
	dd = d.(*decoder)
	if len(dd.impls) != 2 || dd.names[0] != BackendStdlib || dd.names[1] != BackendDjpeg {
		t.Fatalf("chain => %#v", dd.names)
	}
	if _, ok := dd.impls[0].(*stdlibDecoder); !ok {
		t.Fatalf("first impl %T", dd.impls[0])
	}
}

func TestPublicPackagesDoNotReachImageMagick(t *testing.T) {
	// codec must not import the internal ImageMagick reference decoder nor
	// os/exec, and must not mention it in its exported surface.
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			if imp.Path.Value == `"os/exec"` || strings.Contains(imp.Path.Value, "internal/magick") {
				t.Errorf("%s imports %s", f, imp.Path.Value)
			}
		}
	}
}

func TestRootPackageHasNoOSExec(t *testing.T) {
	files, err := filepath.Glob("../*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob: %v %v", files, err)
	}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			if imp.Path.Value == `"os/exec"` || strings.Contains(imp.Path.Value, "djpeg-go/codec") || strings.Contains(imp.Path.Value, "internal/magick") {
				t.Errorf("%s imports %s", f, imp.Path.Value)
			}
		}
	}
}

// ---- djpeg backend ---------------------------------------------------------

func TestDjpegBackendMatchesRoot(t *testing.T) {
	data := readTestFile(t, "random100/img_001.jpg")
	d, _ := NewDecoder(Config{Backends: []Backend{BackendDjpeg}})
	got, err := d.DecodeRaster(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	want, _ := djpeg.DecodeRaster(bytes.NewReader(data))
	if !rastersEqual(got, want) {
		t.Fatal("djpeg backend differs from djpeg.DecodeRaster")
	}
	cfg, err := d.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 138 || cfg.Height != 443 {
		t.Fatalf("DecodeConfig = %+v, %v", cfg, err)
	}
}

func TestDefaultAndPerCallOptions(t *testing.T) {
	data := readTestFile(t, "random100/img_001.jpg")
	for _, b := range []Backend{BackendDjpeg, BackendStdlib} {
		t.Run(string(b), func(t *testing.T) {
			d, _ := NewDecoder(Config{Backends: []Backend{b}, Options: []djpeg.Option{djpeg.WithGrayscaleOutput()}})
			r, err := d.DecodeRaster(bytes.NewReader(data))
			if err != nil || r.Format != djpeg.PixelFormatGray8 {
				t.Fatalf("default option: %v %v", r, err)
			}
			r, err = d.DecodeRaster(bytes.NewReader(data), djpeg.WithRGBOutput())
			if err != nil || r.Format != djpeg.PixelFormatRGB24 {
				t.Fatalf("per-call override: %v %v", r, err)
			}
		})
	}
}

// ---- stdlib backend --------------------------------------------------------

func TestStdlibRGBAndGray(t *testing.T) {
	std, _ := NewDecoder(Config{Backends: []Backend{BackendStdlib}})
	ref, _ := NewDecoder(Config{Backends: []Backend{BackendDjpeg}})
	for _, name := range []string{"random100/img_004.jpg", "random100/img_001.jpg", "gray_8x8.jpg"} {
		t.Run(name, func(t *testing.T) {
			data := readTestFile(t, name)
			got, err := std.DecodeRaster(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			// image/jpeg upsamples chroma with nearest neighbor; compare against
			// the same mode so only IDCT/rounding differences remain.
			want, err := ref.DecodeRaster(bytes.NewReader(data), djpeg.WithUpsampling(djpeg.UpsamplingNearest))
			if err != nil {
				t.Fatal(err)
			}
			if got.Format != want.Format || got.Rect != want.Rect || got.Stride != want.Stride {
				t.Fatalf("layout %v %v %d vs %v %v %d", got.Format, got.Rect, got.Stride, want.Format, want.Rect, want.Stride)
			}
			if d := meanAbsDiff(got, want); d > 1 {
				t.Fatalf("mean abs diff %.2f too large", d)
			}
		})
	}
}

func TestStdlibOutputConversions(t *testing.T) {
	data := readTestFile(t, "random100/img_004.jpg")
	std, _ := NewDecoder(Config{Backends: []Backend{BackendStdlib}})
	gray, err := std.DecodeRaster(bytes.NewReader(data), djpeg.WithGrayscaleOutput())
	if err != nil || gray.Format != djpeg.PixelFormatGray8 || len(gray.Pix) != gray.Rect.Dx()*gray.Rect.Dy() {
		t.Fatalf("gray: %v %v", gray, err)
	}
	g := readTestFile(t, "gray_8x8.jpg")
	rgb, err := std.DecodeRaster(bytes.NewReader(g), djpeg.WithRGBOutput())
	if err != nil || rgb.Format != djpeg.PixelFormatRGB24 {
		t.Fatalf("gray->rgb: %v %v", rgb, err)
	}
	for i := 0; i < len(rgb.Pix); i += 3 {
		if rgb.Pix[i] != rgb.Pix[i+1] || rgb.Pix[i] != rgb.Pix[i+2] {
			t.Fatal("gray->rgb not replicated")
		}
	}
}

func TestStdlibUnsupported(t *testing.T) {
	data := readTestFile(t, "random100/img_001.jpg")
	std, _ := NewDecoder(Config{Backends: []Backend{BackendStdlib}})
	cases := map[string][]djpeg.Option{
		"scale":       {djpeg.WithScale(1, 2)},
		"quantize":    {djpeg.WithQuantizeColors(16)},
		"raw":         {djpeg.WithRawDataOutput()},
		"input cs":    {djpeg.WithInputColorSpace(djpeg.InputRGB)},
		"output cmyk": {djpeg.WithOutputColorSpace(djpeg.ColorSpaceCMYK)},
		"output ycc":  {djpeg.WithOutputColorSpace(djpeg.ColorSpaceYCbCr)},
	}
	for name, opts := range cases {
		if _, err := std.DecodeRaster(bytes.NewReader(data), opts...); !errors.Is(err, djpeg.ErrUnsupported) {
			t.Errorf("%s: DecodeRaster err = %v, want ErrUnsupported", name, err)
		}
		if _, err := std.DecodeConfig(bytes.NewReader(data), opts...); !errors.Is(err, djpeg.ErrUnsupported) {
			t.Errorf("%s: DecodeConfig err = %v, want ErrUnsupported", name, err)
		}
	}
	// 4-component without Adobe marker.
	noAdobe := adobeCMYK(t, 0, [4]byte{'C', 'M', 'Y', 'K'})
	noAdobe[bytes.Index(noAdobe, []byte("Adobe"))] = 'X'
	if _, err := std.DecodeRaster(bytes.NewReader(noAdobe)); !errors.Is(err, djpeg.ErrUnsupported) {
		t.Errorf("no adobe: err = %v", err)
	}
	// Garbage.
	if _, err := std.DecodeRaster(strings.NewReader("not a jpeg")); !errors.Is(err, djpeg.ErrInvalidJPEG) {
		t.Errorf("garbage: err = %v", err)
	}
}

// ---- CMYK polarity ---------------------------------------------------------

func TestCMYKPolarityConsistentAcrossBackends(t *testing.T) {
	variants := map[string][]byte{
		"adobe-cmyk-transform0": adobeCMYK(t, 0, [4]byte{'C', 'M', 'Y', 'K'}),
		"adobe-ycck-transform1": adobeCMYK(t, 1, [4]byte{1, 2, 3, 4}),
		"adobe-ycck-transform2": adobeCMYK(t, 2, [4]byte{1, 2, 3, 4}),
	}
	ref, _ := NewDecoder(Config{Backends: []Backend{BackendDjpeg}})
	std, _ := NewDecoder(Config{Backends: []Backend{BackendStdlib}})
	for name, data := range variants {
		t.Run(name, func(t *testing.T) {
			want, err := ref.DecodeRaster(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if want.Format != djpeg.PixelFormatCMYK32 {
				t.Fatalf("djpeg format = %s", want.Format)
			}
			for label, d := range map[string]Decoder{"stdlib": std} {
				got, err := d.DecodeRaster(bytes.NewReader(data))
				if err != nil {
					t.Fatalf("%s: %v", label, err)
				}
				// Plain CMYK is a straight copy, so it must match exactly. YCCK goes
				// through different YCC->RGB rounding in each implementation.
				tol := 0
				if name != "adobe-cmyk-transform0" {
					tol = 2
				}
				if got.Format != want.Format || got.Rect != want.Rect || len(got.Pix) != len(want.Pix) {
					t.Fatalf("%s: layout mismatch", label)
				}
				for i := range want.Pix {
					d := int(got.Pix[i]) - int(want.Pix[i])
					if d < -tol || d > tol {
						t.Errorf("%s: pix %v, want %v (tol %d)", label, got.Pix, want.Pix, tol)
						break
					}
				}
			}
		})
	}
}

// ---- configs ---------------------------------------------------------------

func TestDecodeConfigConsistentAcrossBackends(t *testing.T) {
	inputs := map[string][]byte{
		"rgb-420": readTestFile(t, "random100/img_001.jpg"),
		"rgb-444": readTestFile(t, "random100/img_004.jpg"),
		"gray":    readTestFile(t, "gray_8x8.jpg"),
		"cmyk-t0": adobeCMYK(t, 0, [4]byte{'C', 'M', 'Y', 'K'}),
		"ycck-t2": adobeCMYK(t, 2, [4]byte{1, 2, 3, 4}),
		"ycck-t1": adobeCMYK(t, 1, [4]byte{1, 2, 3, 4}),
	}
	ref, _ := NewDecoder(Config{Backends: []Backend{BackendDjpeg}})
	std, _ := NewDecoder(Config{Backends: []Backend{BackendStdlib}})
	for name, data := range inputs {
		t.Run(name, func(t *testing.T) {
			want, err := ref.DecodeConfig(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			for label, d := range map[string]Decoder{"stdlib": std} {
				got, err := d.DecodeConfig(bytes.NewReader(data))
				if err != nil {
					t.Fatalf("%s: %v", label, err)
				}
				type key struct {
					W, H, Comps, InComps         int
					PF                           djpeg.PixelFormat
					CS, InCS                     djpeg.ColorSpace
					Adobe                        bool
					Transform                    uint8
					JFIF                         bool
					Baseline, Progressive, Arith bool
					Precision                    int
					Stride                       int
				}
				k := func(c djpeg.Config) key {
					return key{c.Width, c.Height, c.Components, c.InputComponents, c.PixelFormat, c.ColorSpace,
						c.InputColorSpace, c.SawAdobeMarker, c.AdobeTransform, c.SawJFIFMarker,
						c.Baseline, c.Progressive, c.Arithmetic, c.DataPrecision, c.Stride}
				}
				if k(got) != k(want) {
					t.Errorf("%s config\n got %+v\nwant %+v", label, k(got), k(want))
				}
			}
		})
	}
}

func TestDecodeConfigAdobeFields(t *testing.T) {
	data := adobeCMYK(t, 2, [4]byte{1, 2, 3, 4})
	for _, b := range []Backend{BackendDjpeg, BackendStdlib} {
		d, _ := NewDecoder(Config{Backends: []Backend{b}})
		cfg, err := d.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if !cfg.SawAdobeMarker || cfg.AdobeTransform != 2 || cfg.InputComponents != 4 {
			t.Errorf("%s: %+v", b, cfg)
		}
	}
}

// ---- chain -----------------------------------------------------------------

type stubDecoder struct {
	mu       sync.Mutex
	raster   *djpeg.Raster
	err      error
	calls    int
	seenData [][]byte
	order    *[]string
	name     string
}

func (s *stubDecoder) record(r io.Reader) {
	data, _ := io.ReadAll(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.seenData = append(s.seenData, data)
	if s.order != nil {
		*s.order = append(*s.order, s.name)
	}
}

func (s *stubDecoder) DecodeRaster(r io.Reader, _ ...djpeg.Option) (*djpeg.Raster, error) {
	s.record(r)
	return s.raster, s.err
}

func (s *stubDecoder) DecodeConfig(r io.Reader, _ ...djpeg.Option) (djpeg.Config, error) {
	s.record(r)
	if s.err != nil {
		return djpeg.Config{}, s.err
	}
	return djpeg.Config{Width: 7}, nil
}

func TestChainOrderAndReplay(t *testing.T) {
	var order []string
	errA := errors.New("a failed")
	errB := errors.New("b failed")
	good := djpeg.NewRaster(1, 1, djpeg.PixelFormatGray8)
	a := &stubDecoder{err: errA, order: &order, name: "a"}
	b := &stubDecoder{err: errB, order: &order, name: "b"}
	c := &stubDecoder{raster: good, order: &order, name: "c"}
	d := &stubDecoder{raster: good, order: &order, name: "d"}
	chain := &decoder{
		names: []Backend{"a", "b", "c", "d"},
		impls: []backendImpl{a, b, c, d},
	}
	payload := []byte("payload bytes")
	got, err := chain.DecodeRaster(bytes.NewReader(payload))
	if err != nil || got != good {
		t.Fatalf("got %v %v", got, err)
	}
	if strings.Join(order, ",") != "a,b,c" {
		t.Fatalf("order = %v, want a,b,c (d must not run)", order)
	}
	for _, s := range []*stubDecoder{a, b, c} {
		if len(s.seenData) != 1 || !bytes.Equal(s.seenData[0], payload) {
			t.Fatalf("%s saw %q, want full replay", s.name, s.seenData)
		}
	}
	if d.calls != 0 {
		t.Fatal("d was called")
	}

	// DecodeConfig uses the same ordering.
	order = nil
	cfg, err := chain.DecodeConfig(bytes.NewReader(payload))
	if err != nil || cfg.Width != 7 {
		t.Fatalf("config = %+v %v", cfg, err)
	}
	if strings.Join(order, ",") != "a,b,c" {
		t.Fatalf("config order = %v", order)
	}
}

func TestChainAllFail(t *testing.T) {
	errA := errors.New("a failed")
	errB := errors.New("b failed")
	chain := &decoder{
		names: []Backend{"a", "b"},
		impls: []backendImpl{&stubDecoder{err: errA}, &stubDecoder{err: errB}},
	}
	_, err := chain.DecodeRaster(strings.NewReader("x"))
	if !errors.Is(err, errA) || !errors.Is(err, errB) {
		t.Fatalf("err = %v, want both wrapped", err)
	}
	if !strings.Contains(err.Error(), "backend a") || !strings.Contains(err.Error(), "backend b") {
		t.Fatalf("err = %q lacks backend names", err)
	}
	_, err = chain.DecodeConfig(strings.NewReader("x"))
	if !errors.Is(err, errA) || !errors.Is(err, errB) {
		t.Fatalf("config err = %v", err)
	}
}

func TestChainFallsBackOnUnsupportedFeature(t *testing.T) {
	data := readTestFile(t, "random100/img_001.jpg")
	// stdlib cannot scale; djpeg can.
	d, err := NewDecoder(Config{Backends: []Backend{BackendStdlib, BackendDjpeg}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := d.DecodeRaster(bytes.NewReader(data), djpeg.WithScale(1, 2))
	if err != nil {
		t.Fatal(err)
	}
	if r.Rect.Dx() >= 138 {
		t.Fatalf("expected scaled-down output, got %v", r.Rect)
	}

	// Corrupt data: everything fails and the chain reports it.
	if _, err := d.DecodeRaster(strings.NewReader("garbage")); err == nil {
		t.Fatal("expected failure for garbage input")
	}

	// A non-seekable reader is buffered and replayed across backends.
	d, _ = NewDecoder(Config{Backends: []Backend{BackendStdlib, BackendDjpeg}})
	r, err = d.DecodeRaster(onlyReader{bytes.NewReader(data)}, djpeg.WithScale(1, 2))
	if err != nil || r.Format != djpeg.PixelFormatRGB24 {
		t.Fatalf("non-seekable fallback: %v %v", r, err)
	}
}

type onlyReader struct{ r *bytes.Reader }

func (o onlyReader) Read(p []byte) (int, error) { return o.r.Read(p) }
