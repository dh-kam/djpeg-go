package magick

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/internal/portable"
	"github.com/dh-kam/djpeg-go/internal/testutil"
)

// The reference decoder keeps the DecodeRaster/DecodeConfig method shape of
// codec backends so parity tests can treat it like one.
type backendShape interface {
	DecodeRaster(r io.Reader, opts ...djpeg.Option) (*djpeg.Raster, error)
	DecodeConfig(r io.Reader, opts ...djpeg.Option) (djpeg.Config, error)
}

var _ backendShape = (*Decoder)(nil)

// fakeMagick emulates `convert jpeg:- ... <fmt>:-` with image/jpeg. CMYK is
// returned as true CMYK (255 = full ink), like ImageMagick does.
func fakeMagick(ctx context.Context, binary string, args []string, stdin []byte) ([]byte, error) {
	img, err := jpeg.Decode(bytes.NewReader(stdin))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	r, err := portable.RasterFromImage(img)
	if err != nil {
		return nil, err
	}
	switch args[len(args)-1] {
	case "pgm:-":
		if r, err = portable.ConvertRaster(r, djpeg.PixelFormatGray8); err != nil {
			return nil, err
		}
		return append([]byte(fmt.Sprintf("P5\n# fake\n%d %d\n255\n", b.Dx(), b.Dy())), r.Pix...), nil
	case "ppm:-":
		if r, err = portable.ConvertRaster(r, djpeg.PixelFormatRGB24); err != nil {
			return nil, err
		}
		return append([]byte(fmt.Sprintf("P6\n%d %d\n255\n", b.Dx(), b.Dy())), r.Pix...), nil
	case "cmyk:-":
		return r.Pix, nil
	}
	return nil, fmt.Errorf("fake magick: unexpected args %v", args)
}

func newFake(defaults ...djpeg.Option) *Decoder {
	return New(Options{Binary: "convert", Timeout: time.Second, Defaults: defaults, Runner: fakeMagick})
}

func TestNewDefaults(t *testing.T) {
	d := New(Options{})
	if d.opts.Binary != "convert" || d.opts.Timeout != 10*time.Second || d.opts.Runner == nil {
		t.Fatalf("%+v", d.opts)
	}
}

func TestArgsAndFormats(t *testing.T) {
	var got [][]string
	d := New(Options{Binary: "magick", Timeout: time.Second,
		Runner: func(ctx context.Context, bin string, args []string, in []byte) ([]byte, error) {
			if bin != "magick" {
				t.Errorf("binary = %q", bin)
			}
			got = append(got, args)
			return fakeMagick(ctx, bin, args, in)
		}})
	for name, want := range map[string]struct {
		last   string
		format djpeg.PixelFormat
	}{
		"gray_8x8.jpg":          {"pgm:-", djpeg.PixelFormatGray8},
		"random100/img_004.jpg": {"ppm:-", djpeg.PixelFormatRGB24},
	} {
		got = nil
		r, err := d.DecodeRaster(bytes.NewReader(testutil.ReadTestdata(t, name)))
		if err != nil || r.Format != want.format {
			t.Fatalf("%s: %v %v", name, r, err)
		}
		if len(got) != 1 || got[0][0] != "jpeg:-" || got[0][len(got[0])-1] != want.last {
			t.Fatalf("%s: args %v", name, got)
		}
	}
	got = nil
	if _, err := d.DecodeRaster(bytes.NewReader(testutil.AdobeCMYKJPEG(t, 2, [4]byte{1, 2, 3, 4}))); err != nil {
		t.Fatal(err)
	}
	if last := got[0][len(got[0])-1]; last != "cmyk:-" {
		t.Fatalf("cmyk args %v", got[0])
	}
}

func TestCMYKPolarityMatchesGoDecoder(t *testing.T) {
	for name, data := range map[string][]byte{
		"cmyk-t0": testutil.AdobeCMYKJPEG(t, 0, [4]byte{'C', 'M', 'Y', 'K'}),
		"ycck-t1": testutil.AdobeCMYKJPEG(t, 1, [4]byte{1, 2, 3, 4}),
		"ycck-t2": testutil.AdobeCMYKJPEG(t, 2, [4]byte{1, 2, 3, 4}),
	} {
		want, err := djpeg.DecodeRaster(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		got, err := newFake().DecodeRaster(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		tol := 2
		if name == "cmyk-t0" {
			tol = 0
		}
		if got.Format != want.Format || len(got.Pix) != len(want.Pix) {
			t.Fatalf("%s: layout mismatch", name)
		}
		for i := range want.Pix {
			if d := int(got.Pix[i]) - int(want.Pix[i]); d < -tol || d > tol {
				t.Fatalf("%s: pix %v, want %v", name, got.Pix, want.Pix)
			}
		}
	}
}

func TestDecodeConfigMatchesGoDecoder(t *testing.T) {
	for name, data := range map[string][]byte{
		"rgb":  testutil.ReadTestdata(t, "random100/img_001.jpg"),
		"gray": testutil.ReadTestdata(t, "gray_8x8.jpg"),
		"cmyk": testutil.AdobeCMYKJPEG(t, 0, [4]byte{'C', 'M', 'Y', 'K'}),
		"ycck": testutil.AdobeCMYKJPEG(t, 2, [4]byte{1, 2, 3, 4}),
	} {
		want, err := djpeg.DecodeRasterConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		got, err := newFake().DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if got.Width != want.Width || got.Height != want.Height || got.PixelFormat != want.PixelFormat ||
			got.InputComponents != want.InputComponents || got.InputColorSpace != want.InputColorSpace ||
			got.SawAdobeMarker != want.SawAdobeMarker || got.AdobeTransform != want.AdobeTransform ||
			got.SawJFIFMarker != want.SawJFIFMarker || got.ColorSpace != want.ColorSpace {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
	}
}

func TestErrors(t *testing.T) {
	data := testutil.ReadTestdata(t, "gray_8x8.jpg")
	boom := errors.New("boom")
	d := New(Options{Timeout: time.Second, Runner: func(context.Context, string, []string, []byte) ([]byte, error) { return nil, boom }})
	if _, err := d.DecodeRaster(bytes.NewReader(data)); !errors.Is(err, boom) {
		t.Fatalf("runner error = %v", err)
	}

	d = New(Options{Timeout: 20 * time.Millisecond, Runner: func(ctx context.Context, _ string, _ []string, _ []byte) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	if _, err := d.DecodeRaster(bytes.NewReader(data)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout error = %v", err)
	}

	for name, out := range map[string][]byte{
		"wrong size": []byte("P5\n2 2\n255\n\x00\x00\x00\x00"),
		"truncated":  []byte("P5\n8 8\n255\n\x00"),
		"wrong fmt":  []byte("P6\n8 8\n255\n" + strings.Repeat("\x00", 192)),
		"16 bit":     []byte("P5\n8 8\n65535\n"),
		"not pnm":    []byte("GIF89a"),
	} {
		out := out
		d = New(Options{Timeout: time.Second, Runner: func(context.Context, string, []string, []byte) ([]byte, error) { return out, nil }})
		if _, err := d.DecodeRaster(bytes.NewReader(data)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}

	called := false
	d = New(Options{Timeout: time.Second, Runner: func(context.Context, string, []string, []byte) ([]byte, error) { called = true; return nil, nil }})
	if _, err := d.DecodeRaster(bytes.NewReader(data), djpeg.WithScale(1, 2)); !errors.Is(err, djpeg.ErrUnsupported) || called {
		t.Fatalf("scale: err=%v called=%v", err, called)
	}
}

func TestMissingBinary(t *testing.T) {
	d := New(Options{Binary: "/nonexistent/convert-binary"})
	if _, err := d.DecodeRaster(bytes.NewReader(testutil.ReadTestdata(t, "gray_8x8.jpg"))); err == nil {
		t.Fatal("expected error for a missing binary")
	}
}

// lookupMagick finds a real ImageMagick or skips the test.
func lookupMagick(t *testing.T) string {
	t.Helper()
	if env := os.Getenv("DJPEG_MAGICK_BINARY"); env != "" {
		return env
	}
	for _, c := range []string{"magick", "convert"} {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	t.Skip("ImageMagick not installed (set DJPEG_MAGICK_BINARY to override)")
	return ""
}

// TestRenderingParityRandom100 compares the pure-Go decoder against a real
// ImageMagick over the random100 corpus. It is the only place ImageMagick is
// used, and it is skipped when ImageMagick is unavailable.
//
// ImageMagick's libjpeg-turbo build uses a different chroma upsampling path
// than the IJG-exact default, so the comparison uses the Go decoder's
// CompatibilityLibjpegTurbo profile, which is the profile meant to match
// Poppler/ImageMagick style output.
//
// The profile is pixel-exact with ImageMagick (libjpeg-turbo) on the corpus, so
// the default tolerance is zero. DJPEG_MAGICK_MAX_MEAN_DIFF raises the
// per-image mean absolute sample difference allowed, for ImageMagick builds
// that link a different libjpeg. Per-image statistics are logged.
func TestRenderingParityRandom100(t *testing.T) {
	bin := lookupMagick(t)
	maxMean := 0.0
	if v := os.Getenv("DJPEG_MAGICK_MAX_MEAN_DIFF"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			t.Fatalf("bad DJPEG_MAGICK_MAX_MEAN_DIFF: %v", err)
		}
		maxMean = f
	}
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(mustTestdata(t)), "random100", "*.jpg"))
	sort.Strings(files)
	if len(files) == 0 {
		t.Skip("random100 corpus not present")
	}
	ref := New(Options{Binary: bin, Timeout: 30 * time.Second})
	var exact, total int
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		want, err := djpeg.DecodeRaster(bytes.NewReader(data), djpeg.WithCompatibility(djpeg.CompatibilityLibjpegTurbo))
		if err != nil {
			t.Fatalf("%s: go decoder: %v", f, err)
		}
		got, err := ref.DecodeRaster(bytes.NewReader(data))
		if err != nil {
			t.Skipf("ImageMagick unusable here: %v", err)
		}
		if got.Format != want.Format || got.Rect != want.Rect {
			t.Fatalf("%s: layout %v %v vs %v %v", f, got.Format, got.Rect, want.Format, want.Rect)
		}
		var sum, maxd int
		for i := range want.Pix {
			d := int(got.Pix[i]) - int(want.Pix[i])
			if d < 0 {
				d = -d
			}
			sum += d
			if d > maxd {
				maxd = d
			}
		}
		mean := float64(sum) / float64(len(want.Pix))
		total++
		if sum == 0 {
			exact++
		}
		t.Logf("%s mean=%.4f max=%d", filepath.Base(f), mean, maxd)
		if mean > maxMean {
			t.Errorf("%s: mean abs diff %.4f > %.2f", filepath.Base(f), mean, maxMean)
		}
	}
	t.Logf("pixel-exact images: %d/%d", exact, total)
}

func mustTestdata(t *testing.T) string {
	t.Helper()
	// ReadTestdata locates tests/testdata; reuse it to find the directory.
	dir, err := filepath.Abs(filepath.Join("..", "..", "tests", "testdata", "x"))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestRealMagickCMYKPolarity checks, against a real ImageMagick, the polarity
// assumption this package makes about Adobe CMYK/YCCK JPEGs: the normalized
// ImageMagick raster must match the Go decoder's libjpeg-raw samples.
func TestRealMagickCMYKPolarity(t *testing.T) {
	bin := lookupMagick(t)
	ref := New(Options{Binary: bin, Timeout: 30 * time.Second})
	for name, data := range map[string][]byte{
		"cmyk-t0": testutil.AdobeCMYKJPEG(t, 0, [4]byte{'C', 'M', 'Y', 'K'}),
		"ycck-t2": testutil.AdobeCMYKJPEG(t, 2, [4]byte{1, 2, 3, 4}),
	} {
		want, err := djpeg.DecodeRaster(bytes.NewReader(data), djpeg.WithCompatibility(djpeg.CompatibilityLibjpegTurbo))
		if err != nil {
			t.Fatal(err)
		}
		got, err := ref.DecodeRaster(bytes.NewReader(data))
		if err != nil {
			t.Skipf("ImageMagick unusable here: %v", err)
		}
		t.Logf("%s: magick=%v go=%v", name, got.Pix, want.Pix)
		for i := range want.Pix {
			if d := int(got.Pix[i]) - int(want.Pix[i]); d < -8 || d > 8 {
				t.Errorf("%s: sample %d magick=%d go=%d", name, i, got.Pix[i], want.Pix[i])
			}
		}
	}
}

// TestRenderingParityFixtures extends the exactness check to the fixture
// corpus: every sampling layout, odd sizes, progressive and arithmetic files.
func TestRenderingParityFixtures(t *testing.T) {
	bin := lookupMagick(t)
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(mustTestdata(t)), "behavior", "*.jpg"))
	sort.Strings(files)
	if len(files) == 0 {
		t.Skip("behavior fixtures not present")
	}
	ref := New(Options{Binary: bin, Timeout: 30 * time.Second})
	// libjpeg-turbo has no big-gamut color spaces: it decodes the BG-YCC
	// fixture as plain YCbCr, whereas the Go decoder implements the libjpeg 9
	// big-gamut transform.
	noTurboSupport := map[string]string{"bgycc_420.jpg": "big-gamut YCC is a libjpeg 9 feature"}
	for _, f := range files {
		name := filepath.Base(f)
		if why, skip := noTurboSupport[name]; skip {
			t.Logf("%s: skipped (%s)", name, why)
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		want, err := djpeg.DecodeRaster(bytes.NewReader(data), djpeg.WithCompatibility(djpeg.CompatibilityLibjpegTurbo))
		if err != nil {
			t.Errorf("%s: go decoder: %v", name, err)
			continue
		}
		got, err := ref.DecodeRaster(bytes.NewReader(data))
		if err != nil {
			t.Logf("%s: ImageMagick cannot decode it (%v); skipped", name, err)
			continue
		}
		if got.Format != want.Format || got.Rect != want.Rect {
			t.Errorf("%s: layout %v %v vs %v %v", name, got.Format, got.Rect, want.Format, want.Rect)
			continue
		}
		diff, worst := 0, 0
		for i := range want.Pix {
			d := int(got.Pix[i]) - int(want.Pix[i])
			if d < 0 {
				d = -d
			}
			if d > 0 {
				diff++
			}
			if d > worst {
				worst = d
			}
		}
		if diff != 0 {
			t.Errorf("%s: %d of %d samples differ (max %d)", name, diff, len(want.Pix), worst)
		}
	}
}
