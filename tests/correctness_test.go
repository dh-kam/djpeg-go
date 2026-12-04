package djpeggo_test

// Correctness tests that do not depend on the golden file.
//
// The behavior golden file records what the decoder does; these tests state
// what it must do, using oracles that are independent of the code under test:
//
//   - Re-encoding is lossless: the same image written as baseline, optimized,
//     progressive, arithmetic-coded, or with restart intervals has identical
//     quantized coefficients, so every encoding must decode to identical
//     coefficients and pixels.
//   - libjpeg-turbo (via Pillow) decoded the baseline 4:4:4, grayscale and
//     4:1:1 fixtures; the recorded SHA-256 prefixes below are its output.
//   - The fast and float IDCTs approximate the accurate one within the
//     tolerances of the libjpeg algorithms.
//   - BG-YCC conversion follows the jdcolor.c formulas.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"

	djpeg "github.com/dh-kam/djpeg-go"
)

func behaviorFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/behavior/" + name + ".jpg")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// equivalentEncodings maps a re-encoded fixture to the baseline encoding of the
// same quantized coefficients.
var equivalentEncodings = []struct{ variant, baseline string }{
	{"opt_420", "base_420"},
	{"restart_420_r3", "base_420"},
	{"restart_444_r1b", "base_444"},
	{"restart_gray_r2", "gray"},
	{"prog_gray", "gray"},
	{"prog_444", "base_444"},
	{"prog_420", "base_420"},
	{"prog_422", "base_422"},
	{"prog_420_restart", "base_420"},
	{"arith_gray", "gray"},
	{"arith_444", "base_444"},
	{"arith_420", "base_420"},
	{"arith_420_restart", "base_420"},
	{"arith_prog_420", "base_420"},
	{"arith_420_restart_rows", "base_420"},
	{"arith_prog_420_restart4", "base_420"},
}

func TestReencodedFixturesDecodeToIdenticalCoefficients(t *testing.T) {
	for _, p := range equivalentEncodings {
		p := p
		t.Run(p.variant, func(t *testing.T) {
			got, _, err := djpeg.DecodeCoefficients(bytes.NewReader(behaviorFixture(t, p.variant)))
			if err != nil {
				t.Fatalf("%s: %v", p.variant, err)
			}
			want, _, err := djpeg.DecodeCoefficients(bytes.NewReader(behaviorFixture(t, p.baseline)))
			if err != nil {
				t.Fatalf("%s: %v", p.baseline, err)
			}
			if len(got) != len(want) {
				t.Fatalf("component count %d, want %d", len(got), len(want))
			}
			for ci := range want {
				if len(got[ci].Blocks) != len(want[ci].Blocks) {
					t.Fatalf("component %d: %d blocks, want %d", ci, len(got[ci].Blocks), len(want[ci].Blocks))
				}
				for bi := range want[ci].Blocks {
					if got[ci].Blocks[bi] != want[ci].Blocks[bi] {
						t.Fatalf("component %d block %d differs:\n got  %v\n want %v", ci, bi, got[ci].Blocks[bi], want[ci].Blocks[bi])
					}
				}
			}
		})
	}
}

func TestReencodedFixturesDecodeToIdenticalPixels(t *testing.T) {
	optionSets := map[string][]djpeg.Option{
		"default":  nil,
		"nosmooth": {djpeg.WithNoSmooth()},
		"poppler":  {djpeg.WithCompatibility(djpeg.CompatibilityPopplerPDF)},
		"scale1_2": {djpeg.WithScale(1, 2)},
		"idctfast": {djpeg.WithIDCT(djpeg.IDCTFast)},
		"idctflt":  {djpeg.WithIDCT(djpeg.IDCTFloat)},
		"gray":     {djpeg.WithGrayscaleOutput()},
	}
	for _, p := range equivalentEncodings {
		for oname, opts := range optionSets {
			p, oname, opts := p, oname, opts
			t.Run(p.variant+"/"+oname, func(t *testing.T) {
				got, err := djpeg.DecodeRaster(bytes.NewReader(behaviorFixture(t, p.variant)), opts...)
				if err != nil {
					t.Fatal(err)
				}
				want, err := djpeg.DecodeRaster(bytes.NewReader(behaviorFixture(t, p.baseline)), opts...)
				if err != nil {
					t.Fatal(err)
				}
				if got.Format != want.Format || got.Rect != want.Rect || !bytes.Equal(got.Pix, want.Pix) {
					t.Fatal("pixels differ between equivalent encodings")
				}
			})
		}
	}
}

// libjpeg-turbo decodes these fixtures without chroma smoothing, so the
// non-fancy path must reproduce it exactly.
func TestMatchesLibjpegTurboReference(t *testing.T) {
	cases := []struct {
		name string
		opts []djpeg.Option
		want string // SHA-256 prefix of Pillow/libjpeg-turbo output
	}{
		{"base_444", nil, "0e58986283e87e8424777979e83d675e"},
		{"gray", nil, "795e3d6f7581b36c8ebaffdb3bf64e86"},
		{"base_411", []djpeg.Option{djpeg.WithNoSmooth()}, "e2af43638c467ff91b1fc22bfce28991"},
		{"base_411", []djpeg.Option{djpeg.WithCompatibility(djpeg.CompatibilityPopplerPDF)}, "e2af43638c467ff91b1fc22bfce28991"},
	}
	for _, c := range cases {
		r, err := djpeg.DecodeRaster(bytes.NewReader(behaviorFixture(t, c.name)), c.opts...)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		sum := sha256.Sum256(r.Pix)
		if got := hex.EncodeToString(sum[:])[:32]; got != c.want {
			t.Errorf("%s %v: sha256 %s, libjpeg-turbo %s", c.name, c.opts == nil, got, c.want)
		}
	}
}

func TestFastAndFloatIDCTApproximateAccurateIDCT(t *testing.T) {
	names := []string{"base_444", "gray", "base_420", "base_422", "base_411", "prog_420", "arith_420", "bgycc_420", "restart_444_r1b"}
	for _, name := range names {
		data := behaviorFixture(t, name)
		ref, err := djpeg.DecodeRaster(bytes.NewReader(data), djpeg.WithNoSmooth(), djpeg.WithIDCT(djpeg.IDCTInt))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, c := range []struct {
			label  string
			method djpeg.IDCTMethod
			maxErr int
		}{{"fast", djpeg.IDCTFast, 8}, {"float", djpeg.IDCTFloat, 4}} {
			r, err := djpeg.DecodeRaster(bytes.NewReader(data), djpeg.WithNoSmooth(), djpeg.WithIDCT(c.method))
			if err != nil {
				t.Fatalf("%s/%s: %v", name, c.label, err)
			}
			worst, sum := 0, 0
			for i := range r.Pix {
				d := int(r.Pix[i]) - int(ref.Pix[i])
				if d < 0 {
					d = -d
				}
				sum += d
				if d > worst {
					worst = d
				}
			}
			if worst > c.maxErr || float64(sum)/float64(len(r.Pix)) > 1.0 {
				t.Errorf("%s/%s: max error %d (limit %d), mean %.3f", name, c.label, worst, c.maxErr, float64(sum)/float64(len(r.Pix)))
			}
		}
	}
}

func TestBigGamutYCCConversionFormula(t *testing.T) {
	data := behaviorFixture(t, "bgycc_420")
	comps, cfg, err := djpeg.DecodeRawComponents(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	img, err := djpeg.DecodeRaster(bytes.NewReader(data), djpeg.WithUpsampling(djpeg.UpsamplingNearest))
	if err != nil {
		t.Fatal(err)
	}
	fix := func(x float64) int { return int(x*65536 + 0.5) }
	clamp := func(v int) byte {
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return byte(v)
	}
	for y := 0; y < cfg.Height; y++ {
		for x := 0; x < cfg.Width; x++ {
			yy := int(comps[0].Pix[y*comps[0].Stride+x])
			cb := int(comps[1].Pix[(y/2)*comps[1].Stride+x/2]) - 128
			cr := int(comps[2].Pix[(y/2)*comps[2].Stride+x/2]) - 128
			want := [3]byte{
				clamp(yy + (fix(2.804)*cr+32768)>>16),
				clamp(yy + ((-fix(0.688272572))*cb+32768+(-fix(1.428272572))*cr)>>16),
				clamp(yy + (fix(3.544)*cb+32768)>>16),
			}
			o := y*img.Stride + 3*x
			got := [3]byte{img.Pix[o], img.Pix[o+1], img.Pix[o+2]}
			if got != want {
				t.Fatalf("pixel (%d,%d) = %v, want %v", x, y, got, want)
			}
		}
	}
}

// Valid files must never panic, whatever the option combination.
func TestValidFixturesNeverPanic(t *testing.T) {
	names := []string{"base_411", "bgycc_420", "arith_444", "arith_prog_420", "prog_420", "cmyk_pillow", "cmyk_pillow_prog", "rgb_components", "rgb_no_transform"}
	optionSets := [][]djpeg.Option{
		nil,
		{djpeg.WithFast()},
		{djpeg.WithNoSmooth()},
		{djpeg.WithIDCT(djpeg.IDCTFloat)},
		{djpeg.WithCompatibility(djpeg.CompatibilityPopplerPDF)},
		{djpeg.WithScale(1, 4)},
		{djpeg.WithQuantizeColors(16)},
	}
	for _, name := range names {
		for i, opts := range optionSets {
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("%s option set %d panicked: %v", name, i, r)
					}
				}()
				_, _ = djpeg.DecodeRaster(bytes.NewReader(behaviorFixture(t, name)), opts...)
			}()
		}
	}
}
