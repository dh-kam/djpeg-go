package djpeggo_test

// Behavior pinning ("characterization") tests.
//
// These tests record what the decoder does today across a wide matrix of
// inputs, options and API entry points, and fail when any recorded result
// changes. They exist so that internal restructuring can be proven
// behavior-preserving: every case goes through the public API (or the CLI and
// codec facades), never through internal packages.
//
// Results are stored as short fingerprints in testdata/behavior/golden.json.
// Regenerate deliberately, after reviewing why output changed:
//
//	go test ./tests -run TestBehaviorGolden -update-golden
//
// Cases whose output depends on floating point (float IDCT, output gamma) are
// only compared on amd64, where the reference values were recorded.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image/color"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/codec"
	"github.com/dh-kam/djpeg-go/internal/djpegcli"
	"github.com/dh-kam/djpeg-go/internal/testutil"
)

var updateGolden = flag.Bool("update-golden", false, "rewrite tests/testdata/behavior/golden.json from current behavior")

const goldenPath = "testdata/behavior/golden.json"

// ---- fingerprints -----------------------------------------------------------

func fp(parts ...[]byte) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func fpString(s string) string { return fp([]byte(s)) }

func errClass(err error) string {
	var classes []string
	for name, target := range map[string]error{
		"InvalidJPEG":   djpeg.ErrInvalidJPEG,
		"Unsupported":   djpeg.ErrUnsupported,
		"InvalidOption": djpeg.ErrInvalidOption,
		"MemoryLimit":   djpeg.ErrMemoryLimit,
	} {
		if errors.Is(err, target) {
			classes = append(classes, name)
		}
	}
	sort.Strings(classes)
	if len(classes) == 0 {
		return "other"
	}
	return strings.Join(classes, "+")
}

func describeErr(err error) string {
	return fmt.Sprintf("err[%s] %s", errClass(err), err.Error())
}

func palFP(p color.Palette) string {
	var b bytes.Buffer
	for _, c := range p {
		r, g, bl, a := c.RGBA()
		fmt.Fprintf(&b, "%d,%d,%d,%d;", r, g, bl, a)
	}
	return fp(b.Bytes())
}

func describeRaster(r *djpeg.Raster, err error) string {
	if err != nil {
		return describeErr(err)
	}
	return fmt.Sprintf("ok %s %dx%d s%d %s pal=%d:%s", r.Format, r.Rect.Dx(), r.Rect.Dy(), r.Stride,
		fp(r.Pix), len(r.Palette), palFP(r.Palette))
}

func describeConfig(c djpeg.Config, err error) string {
	if err != nil {
		return describeErr(err)
	}
	js, jerr := json.Marshal(c)
	if jerr != nil {
		return "json-error " + jerr.Error()
	}
	return fmt.Sprintf("ok %dx%d %s/%s in=%d %s", c.Width, c.Height, c.PixelFormat, c.ColorSpace, c.InputComponents, fp(js))
}

var digitRun = regexp.MustCompile(`[0-9]+`)

// safely runs a scenario and records a panic as a result. Indices in the panic
// text are masked so that harmless internal reshuffling does not look like a
// behavior change; the panic itself still is one.
func safely(fn func() string) (out string) {
	defer func() {
		if r := recover(); r != nil {
			out = "PANIC: " + digitRun.ReplaceAllString(fmt.Sprint(r), "N")
		}
	}()
	return fn()
}

// ---- inputs -----------------------------------------------------------------

type input struct {
	name string
	data []byte
	// big inputs get a reduced option matrix to keep the suite fast.
	big bool
}

func loadInputs(t *testing.T) (small []input, random100 []input) {
	t.Helper()
	add := func(list *[]input, name, path string, big bool) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		*list = append(*list, input{name: name, data: data, big: big})
	}
	files, _ := filepath.Glob("testdata/behavior/*.jpg")
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatal("no behavior fixtures; run scripts/gen_behavior_fixtures.py")
	}
	for _, f := range files {
		add(&small, "behavior/"+strings.TrimSuffix(filepath.Base(f), ".jpg"), f, false)
	}
	for _, n := range []string{"color_8x8_444", "color_16x16_420", "gray_8x8", "test_420", "test_color", "test_gray", "test_progressive"} {
		add(&small, "testdata/"+n, "testdata/"+n+".jpg", false)
	}
	add(&small, "testdata/pdf-reader-geotopo", "testdata/pdf-reader-geotopo-p76-rgb-mismatch/input-geotopo-p76-rgb.jpg", true)

	cm := func(name string, tr byte, ids [4]byte) {
		small = append(small, input{name: "cmyk/" + name, data: testutil.AdobeCMYKJPEG(t, tr, ids)})
	}
	cm("t0_cmyk_ids", 0, [4]byte{'C', 'M', 'Y', 'K'})
	cm("t1_ids1234", 1, [4]byte{1, 2, 3, 4})
	cm("t2_ids1234", 2, [4]byte{1, 2, 3, 4})
	cm("t0_ids1234", 0, [4]byte{1, 2, 3, 4})
	cm("t2_cmyk_ids", 2, [4]byte{'C', 'M', 'Y', 'K'})
	noAdobe := testutil.AdobeCMYKJPEG(t, 0, [4]byte{'C', 'M', 'Y', 'K'})
	noAdobe[bytes.Index(noAdobe, []byte("Adobe"))] = 'X'
	small = append(small, input{name: "cmyk/no_adobe_marker", data: noAdobe})

	rfiles, _ := filepath.Glob("testdata/random100/*.jpg")
	sort.Strings(rfiles)
	for _, f := range rfiles {
		add(&random100, "random100/"+strings.TrimSuffix(filepath.Base(f), ".jpg"), f, true)
	}
	return small, random100
}

// ---- option matrix ----------------------------------------------------------

type optSet struct {
	name string
	opts []djpeg.Option
	// floatSensitive cases depend on float arithmetic and are amd64-only.
	floatSensitive bool
}

func fullMatrix() []optSet {
	return []optSet{
		{name: "default"},
		{name: "nosmooth", opts: []djpeg.Option{djpeg.WithNoSmooth()}},
		{name: "fast", opts: []djpeg.Option{djpeg.WithFast()}},
		{name: "idct_int", opts: []djpeg.Option{djpeg.WithIDCT(djpeg.IDCTInt)}},
		{name: "idct_fast", opts: []djpeg.Option{djpeg.WithIDCT(djpeg.IDCTFast)}},
		{name: "idct_float", opts: []djpeg.Option{djpeg.WithIDCT(djpeg.IDCTFloat)}, floatSensitive: true},
		{name: "poppler", opts: []djpeg.Option{djpeg.WithCompatibility(djpeg.CompatibilityPopplerPDF)}},
		{name: "ijg9", opts: []djpeg.Option{djpeg.WithCompatibility(djpeg.CompatibilityIJG9)}},
		{name: "upsample_nearest", opts: []djpeg.Option{djpeg.WithUpsampling(djpeg.UpsamplingNearest)}},
		{name: "upsample_fancy", opts: []djpeg.Option{djpeg.WithUpsampling(djpeg.UpsamplingFancy)}},
		{name: "chroma_idct_off", opts: []djpeg.Option{djpeg.WithChromaIDCTScaling(false)}},
		{name: "chroma_idct_on", opts: []djpeg.Option{djpeg.WithChromaIDCTScaling(true)}},
		{name: "blocksmooth_off", opts: []djpeg.Option{djpeg.WithBlockSmoothing(false)}},
		{name: "blocksmooth_on", opts: []djpeg.Option{djpeg.WithBlockSmoothing(true)}},
		{name: "scale_1_2", opts: []djpeg.Option{djpeg.WithScale(1, 2)}},
		{name: "scale_1_4", opts: []djpeg.Option{djpeg.WithScale(1, 4)}},
		{name: "scale_1_8", opts: []djpeg.Option{djpeg.WithScale(1, 8)}},
		{name: "scale_3_4", opts: []djpeg.Option{djpeg.WithScale(3, 4)}},
		{name: "scale_2_1", opts: []djpeg.Option{djpeg.WithScale(2, 1)}},
		{name: "out_gray", opts: []djpeg.Option{djpeg.WithGrayscaleOutput()}},
		{name: "out_rgb", opts: []djpeg.Option{djpeg.WithRGBOutput()}},
		{name: "out_cmyk", opts: []djpeg.Option{djpeg.WithOutputColorSpace(djpeg.ColorSpaceCMYK)}},
		{name: "out_ycc", opts: []djpeg.Option{djpeg.WithOutputColorSpace(djpeg.ColorSpaceYCbCr)}},
		{name: "in_rgb", opts: []djpeg.Option{djpeg.WithInputColorSpace(djpeg.InputRGB)}},
		{name: "in_ycc", opts: []djpeg.Option{djpeg.WithInputColorSpace(djpeg.InputYCbCr)}},
		{name: "in_cmyk", opts: []djpeg.Option{djpeg.WithInputColorSpace(djpeg.InputCMYK)}},
		{name: "in_ycck_out_cmyk", opts: []djpeg.Option{djpeg.WithInputColorSpace(djpeg.InputYCCK), djpeg.WithOutputColorSpace(djpeg.ColorSpaceCMYK)}},
		{name: "ctransform_none", opts: []djpeg.Option{djpeg.WithColorTransform(djpeg.ColorTransformNone)}},
		{name: "ctransform_subgreen", opts: []djpeg.Option{djpeg.WithColorTransform(djpeg.ColorTransformSubtractGreen)}},
		{name: "quant16", opts: []djpeg.Option{djpeg.WithQuantizeColors(16)}},
		{name: "quant64_onepass", opts: []djpeg.Option{djpeg.WithQuantizeColors(64), djpeg.WithQuantizationMode(djpeg.QuantizationOnePass)}},
		{name: "quant64_none", opts: []djpeg.Option{djpeg.WithQuantizeColors(64), djpeg.WithDitherMode(djpeg.DitherNone)}},
		{name: "quant32_ordered", opts: []djpeg.Option{djpeg.WithQuantizeColors(32), djpeg.WithDitherMode(djpeg.DitherOrdered)}},
		{name: "quant32_fs_twopass", opts: []djpeg.Option{djpeg.WithQuantizeColors(32), djpeg.WithDitherMode(djpeg.DitherFloydSteinberg), djpeg.WithQuantizationMode(djpeg.QuantizationTwoPass)}},
		{name: "quant_gray8", opts: []djpeg.Option{djpeg.WithGrayscaleOutput(), djpeg.WithQuantizeColors(8)}},
		{name: "maxmem_tiny", opts: []djpeg.Option{djpeg.WithMaxMemory(1024)}},
		{name: "gamma_2_2", opts: []djpeg.Option{djpeg.WithOutputGamma(2.2)}, floatSensitive: true},
		{name: "buffered", opts: []djpeg.Option{djpeg.WithBufferedImage()}},
		{name: "raw_option_on_raster", opts: []djpeg.Option{djpeg.WithRawDataOutput()}},
		{name: "turbo", opts: []djpeg.Option{djpeg.WithCompatibility(djpeg.CompatibilityLibjpegTurbo)}},
	}
}

// reducedMatrix is applied to large inputs.
func reducedMatrix() []optSet {
	keep := map[string]bool{
		"default": true, "nosmooth": true, "poppler": true, "turbo": true, "idct_fast": true,
		"scale_1_2": true, "out_gray": true, "quant32_fs_twopass": true,
	}
	var out []optSet
	for _, o := range fullMatrix() {
		if keep[o.name] {
			out = append(out, o)
		}
	}
	return out
}

func coreMatrix() []optSet {
	keep := map[string]bool{"default": true, "nosmooth": true, "poppler": true, "turbo": true}
	var out []optSet
	for _, o := range fullMatrix() {
		if keep[o.name] {
			out = append(out, o)
		}
	}
	return out
}

// ---- result recording -------------------------------------------------------

type recorder struct {
	mu      map[string]string
	skipped map[string]bool // float-sensitive keys, compared only on amd64
}

func newRecorder() *recorder {
	return &recorder{mu: map[string]string{}, skipped: map[string]bool{}}
}

func (r *recorder) put(key, val string, floatSensitive bool) {
	if _, dup := r.mu[key]; dup {
		panic("duplicate golden key " + key)
	}
	r.mu[key] = val
	if floatSensitive {
		r.skipped[key] = true
	}
}

// ---- scenarios --------------------------------------------------------------

func rasterCase(in input, o optSet) string {
	return safely(func() string {
		r, err := djpeg.DecodeRaster(bytes.NewReader(in.data), o.opts...)
		return describeRaster(r, err)
	})
}

func configCase(in input, o optSet) string {
	return safely(func() string {
		c, err := djpeg.DecodeRasterConfig(bytes.NewReader(in.data), o.opts...)
		return describeConfig(c, err)
	})
}

func imageCase(in input) string {
	return safely(func() string {
		img, err := djpeg.Decode(bytes.NewReader(in.data))
		if err != nil {
			return describeErr(err)
		}
		b := img.Bounds()
		h := sha256.New()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				r, g, bl, a := img.At(x, y).RGBA()
				fmt.Fprintf(h, "%d,%d,%d,%d;", r, g, bl, a)
			}
		}
		return fmt.Sprintf("ok %T %v %s", img, b, hex.EncodeToString(h.Sum(nil))[:16])
	})
}

func stdConfigCase(in input) string {
	return safely(func() string {
		c, err := djpeg.DecodeConfig(bytes.NewReader(in.data))
		if err != nil {
			return describeErr(err)
		}
		return fmt.Sprintf("ok %dx%d %T", c.Width, c.Height, c.ColorModel)
	})
}

func rawComponentsCase(in input) string {
	return safely(func() string {
		comps, cfg, err := djpeg.DecodeRawComponents(bytes.NewReader(in.data))
		if err != nil {
			return describeErr(err)
		}
		h := sha256.New()
		for _, c := range comps {
			fmt.Fprintf(h, "%+v|%d|%d|%d|", c.Component, c.Width, c.Height, c.Stride)
			h.Write(c.Pix)
		}
		js, _ := json.Marshal(cfg)
		return fmt.Sprintf("ok n=%d %s cfg=%s", len(comps), hex.EncodeToString(h.Sum(nil))[:16], fp(js))
	})
}

func coefficientsCase(in input) string {
	return safely(func() string {
		comps, cfg, err := djpeg.DecodeCoefficients(bytes.NewReader(in.data))
		if err != nil {
			return describeErr(err)
		}
		h := sha256.New()
		for _, c := range comps {
			fmt.Fprintf(h, "%+v|%d|%d|", c.Component, c.WidthInBlocks, c.HeightInBlocks)
			for _, b := range c.Blocks {
				for _, v := range b {
					fmt.Fprintf(h, "%d,", v)
				}
			}
		}
		js, _ := json.Marshal(cfg)
		return fmt.Sprintf("ok n=%d %s cfg=%s", len(comps), hex.EncodeToString(h.Sum(nil))[:16], fp(js))
	})
}

// scanlineCase drives the low-level Decoder.
func scanlineCase(in input, mode string) string {
	return safely(func() string {
		dec := djpeg.NewDecoder(bytes.NewReader(in.data))
		if _, err := dec.ReadHeader(); err != nil {
			return "header " + describeErr(err)
		}
		if err := dec.Start(); err != nil {
			return "start " + describeErr(err)
		}
		cfg := dec.OutputConfig()
		stride := cfg.Stride
		width := cfg.Width
		if mode == "crop" {
			x, w, err := dec.CropScanline(width/4, width/2)
			if err != nil {
				return "crop " + describeErr(err)
			}
			stride = w * cfg.Components
			width = w
			_ = x
		}
		h := sha256.New()
		rows := 0
		switch mode {
		case "rows", "crop":
			for y := 0; y < cfg.Height; y++ {
				row := make([]byte, stride)
				n, err := dec.ReadScanlines([][]byte{row})
				if err != nil {
					return fmt.Sprintf("rows=%d %s", rows, describeErr(err))
				}
				if n == 0 {
					break
				}
				h.Write(row)
				rows++
			}
		case "multi":
			for rows < cfg.Height {
				batch := make([][]byte, 0, 4)
				for i := 0; i < 4 && rows+i < cfg.Height; i++ {
					batch = append(batch, make([]byte, stride))
				}
				n, err := dec.ReadScanlines(batch)
				if err != nil {
					return fmt.Sprintf("rows=%d %s", rows, describeErr(err))
				}
				if n == 0 {
					break
				}
				for _, r := range batch[:n] {
					h.Write(r)
				}
				rows += n
			}
		case "skip":
			skipped, err := dec.SkipScanlines(cfg.Height / 3)
			if err != nil {
				return "skip " + describeErr(err)
			}
			fmt.Fprintf(h, "skipped=%d;", skipped)
			for y := skipped; y < cfg.Height; y++ {
				row := make([]byte, stride)
				n, err := dec.ReadScanlines([][]byte{row})
				if err != nil {
					return fmt.Sprintf("rows=%d %s", rows, describeErr(err))
				}
				if n == 0 {
					break
				}
				h.Write(row)
				rows++
			}
		}
		if err := dec.Finish(); err != nil {
			return fmt.Sprintf("rows=%d finish %s", rows, describeErr(err))
		}
		return fmt.Sprintf("ok rows=%d w=%d %s scan=%d", rows, width, hex.EncodeToString(h.Sum(nil))[:16], dec.OutputScanline())
	})
}

// headerStateCase pins everything the header-level accessors expose.
func headerStateCase(in input) string {
	return safely(func() string {
		var opts []djpeg.Option
		opts = append(opts, djpeg.WithSavedMarkers(djpeg.MarkerCOM, 0xFFFF))
		for i := 0; i < 16; i++ {
			opts = append(opts, djpeg.WithSavedMarkers(djpeg.MarkerAPP0+i, 0xFFFF))
		}
		dec := djpeg.NewDecoder(bytes.NewReader(in.data), opts...)
		cfg, err := dec.ReadHeader()
		if err != nil {
			return describeErr(err)
		}
		var b bytes.Buffer
		js, _ := json.Marshal(cfg)
		fmt.Fprintf(&b, "cfg=%s;", js)
		for _, m := range dec.Markers() {
			fmt.Fprintf(&b, "marker %x %d %x;", m.Code, m.OriginalLength, m.Data)
		}
		for i := 0; i < 4; i++ {
			if q, ok := dec.QuantizationTable(i); ok {
				fmt.Fprintf(&b, "q%d %v %v;", i, q.Values, q.SentTable)
			}
			for _, cl := range []djpeg.HuffmanTableClass{djpeg.HuffmanTableDC, djpeg.HuffmanTableAC} {
				if h, ok := dec.HuffmanTable(i, cl); ok {
					fmt.Fprintf(&b, "h%d/%v %v %v %v;", i, cl, h.Bits, h.Values, h.SentTable)
				}
			}
		}
		fmt.Fprintf(&b, "arith=%v;", dec.ArithmeticConditioningTables())
		fmt.Fprintf(&b, "comps=%+v;", dec.Components())
		fmt.Fprintf(&b, "restart=%d ccir=%v prog=%v arithmetic=%v baseline=%v multi=%v;",
			dec.RestartInterval(), dec.CCIR601Sampling(), dec.IsProgressive(), dec.IsArithmetic(), dec.IsBaseline(), dec.HasMultipleScans())
		fmt.Fprintf(&b, "scan=%+v;", dec.ScanParameters())
		return fmt.Sprintf("ok markers=%d %s", len(dec.Markers()), fp(b.Bytes()))
	})
}

// cliCase runs the djpeg command in-process on stdin/stdout.
func cliCase(in input, args []string) string {
	return safely(func() string {
		cmd := djpegcli.NewRootCommand()
		var out, errOut bytes.Buffer
		cmd.SetIn(bytes.NewReader(in.data))
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			return fmt.Sprintf("err %s out=%d:%s", err.Error(), out.Len(), fp(out.Bytes()))
		}
		return fmt.Sprintf("ok out=%d:%s", out.Len(), fp(out.Bytes()))
	})
}

var cliFlagSets = [][]string{
	{"--ppm"},
	{"--bmp"},
	{"--os2"},
	{"--gif"},
	{"--gif0"},
	{"--targa"},
	{"--rle"},
	{"--ppm", "--scale", "1/2"},
	{"--ppm", "--scale", "1/8"},
	{"--grayscale", "--bmp"},
	{"--rgb", "--targa"},
	{"--colors", "16", "--gif"},
	{"--colors", "32", "--dither", "ordered", "--bmp"},
	{"--colors", "64", "--onepass", "--dither", "none", "--ppm"},
	{"--dct", "fast", "--ppm"},
	{"--dct", "float", "--ppm"},
	{"--nosmooth", "--fast", "--ppm"},
	{"--compatibility", "poppler-pdf", "--ppm"},
	{"--output-colorspace", "cmyk", "--ppm"},
	{"--input-colorspace", "rgb", "--ppm"},
	{"--color-transform", "none", "--ppm"},
	{"--maxmemory", "1", "--ppm"},
}

func codecCase(in input, backends []codec.Backend, opts []djpeg.Option) string {
	return safely(func() string {
		dec, err := codec.NewDecoder(codec.Config{Backends: backends})
		if err != nil {
			return describeErr(err)
		}
		res, err := dec.DecodeRasterContext(context.Background(), bytes.NewReader(in.data), opts...)
		if err != nil {
			return describeErr(err)
		}
		r := res.Raster
		pix := fp(r.Pix)
		if res.Backend == codec.BackendStdlib {
			pix = "-" // stdlib pixels depend on the Go release; layout only
		}
		return fmt.Sprintf("ok backend=%s %s %dx%d s%d %s", res.Backend, r.Format, r.Rect.Dx(), r.Rect.Dy(), r.Stride, pix)
	})
}

// mutations derives deterministic damaged variants of a valid file.
func mutations(name string, data []byte) map[string][]byte {
	out := map[string][]byte{}
	for _, pct := range []int{10, 25, 50, 75, 95} {
		out[fmt.Sprintf("trunc%d", pct)] = append([]byte(nil), data[:len(data)*pct/100]...)
	}
	out["trunc_last1"] = append([]byte(nil), data[:len(data)-1]...)
	out["trunc_last2"] = append([]byte(nil), data[:len(data)-2]...)
	for seed := int64(1); seed <= 4; seed++ {
		rnd := rand.New(rand.NewSource(seed*7919 + int64(len(name))))
		m := append([]byte(nil), data...)
		// Damage the entropy-coded part: skip the first 100 bytes or so of headers.
		lo := len(m) / 3
		for i := 0; i < 6; i++ {
			m[lo+rnd.Intn(len(m)-lo)] ^= byte(1 << uint(rnd.Intn(8)))
		}
		out[fmt.Sprintf("flip_scan_seed%d", seed)] = m
	}
	for seed := int64(1); seed <= 3; seed++ {
		rnd := rand.New(rand.NewSource(seed*104729 + int64(len(name))))
		m := append([]byte(nil), data...)
		hi := len(m) / 3
		if hi < 4 {
			hi = len(m)
		}
		for i := 0; i < 2; i++ {
			m[2+rnd.Intn(hi-2)] ^= byte(1 << uint(rnd.Intn(8)))
		}
		out[fmt.Sprintf("flip_header_seed%d", seed)] = m
	}
	return out
}

var staticBadInputs = map[string][]byte{
	"empty":          {},
	"one_byte":       {0xff},
	"soi_only":       {0xff, 0xd8},
	"soi_eoi":        {0xff, 0xd8, 0xff, 0xd9},
	"garbage":        []byte("this is not a jpeg file at all"),
	"png_signature":  {0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a},
	"soi_garbage":    append([]byte{0xff, 0xd8}, bytes.Repeat([]byte{0x00}, 64)...),
	"soi_sof_trunc":  {0xff, 0xd8, 0xff, 0xc0, 0x00, 0x11, 0x08},
	"zero_dimension": {0xff, 0xd8, 0xff, 0xc0, 0x00, 0x0b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x01, 0x01, 0x11, 0x00, 0xff, 0xd9},
}

// ---- the test ---------------------------------------------------------------

func collectBehavior(t *testing.T) *recorder {
	t.Helper()
	rec := newRecorder()
	small, random100 := loadInputs(t)

	for _, in := range small {
		in := in
		matrix := fullMatrix()
		if in.big {
			matrix = reducedMatrix()
		}
		for _, o := range matrix {
			rec.put("raster/"+in.name+"/"+o.name, rasterCase(in, o), o.floatSensitive)
		}
		for _, o := range []optSet{fullMatrix()[0], fullMatrix()[14], fullMatrix()[19], fullMatrix()[21]} {
			rec.put("config/"+in.name+"/"+o.name, configCase(in, o), false)
		}
		rec.put("image/"+in.name, imageCase(in), false)
		rec.put("stdconfig/"+in.name, stdConfigCase(in), false)
		rec.put("raw/"+in.name, rawComponentsCase(in), false)
		rec.put("coef/"+in.name, coefficientsCase(in), false)
		rec.put("header/"+in.name, headerStateCase(in), false)
		for _, mode := range []string{"rows", "multi", "skip", "crop"} {
			rec.put("scanline/"+in.name+"/"+mode, scanlineCase(in, mode), false)
		}
	}

	for i, in := range random100 {
		matrix := coreMatrix()
		if i%10 == 0 {
			matrix = reducedMatrix()
		}
		for _, o := range matrix {
			rec.put("raster/"+in.name+"/"+o.name, rasterCase(in, o), o.floatSensitive)
		}
		if i%10 == 0 {
			rec.put("config/"+in.name+"/default", configCase(in, fullMatrix()[0]), false)
			rec.put("raw/"+in.name, rawComponentsCase(in), false)
			rec.put("coef/"+in.name, coefficientsCase(in), false)
			rec.put("header/"+in.name, headerStateCase(in), false)
			rec.put("scanline/"+in.name+"/skip", scanlineCase(in, "skip"), false)
			rec.put("scanline/"+in.name+"/crop", scanlineCase(in, "crop"), false)
		}
	}

	// Damaged and malformed input: error class, message and any partial output.
	for _, base := range []string{"behavior/base_420", "behavior/prog_420", "behavior/arith_420", "behavior/restart_420_r3", "behavior/gray", "behavior/prog_420_restart", "cmyk/t2_ids1234"} {
		var data []byte
		for _, in := range small {
			if in.name == base {
				data = in.data
			}
		}
		if data == nil {
			t.Fatalf("missing base input %s", base)
		}
		for mname, md := range mutations(base, data) {
			in := input{name: base + "!" + mname, data: md}
			rec.put("damaged/"+in.name+"/raster", rasterCase(in, fullMatrix()[0]), false)
			rec.put("damaged/"+in.name+"/config", configCase(in, fullMatrix()[0]), false)
			rec.put("damaged/"+in.name+"/coef", coefficientsCase(in), false)
			rec.put("damaged/"+in.name+"/rows", scanlineCase(in, "rows"), false)
		}
	}
	for name, data := range staticBadInputs {
		in := input{name: name, data: data}
		rec.put("bad/"+name+"/raster", rasterCase(in, fullMatrix()[0]), false)
		rec.put("bad/"+name+"/config", configCase(in, fullMatrix()[0]), false)
		rec.put("bad/"+name+"/image", imageCase(in), false)
		rec.put("bad/"+name+"/raw", rawComponentsCase(in), false)
		rec.put("bad/"+name+"/coef", coefficientsCase(in), false)
	}

	// CLI output across formats and flags.
	cliInputs := map[string]bool{
		"behavior/base_420": true, "behavior/prog_420": true, "behavior/arith_444": true, "behavior/gray": true,
		"behavior/restart_444_r1b": true, "behavior/rgb_components": true, "behavior/cmyk_pillow": true,
		"testdata/test_color": true, "cmyk/t2_ids1234": true, "behavior/tiny_9x7_420": true,
	}
	for _, in := range small {
		if !cliInputs[in.name] {
			continue
		}
		for _, args := range cliFlagSets {
			key := "cli/" + in.name + "/" + strings.Join(args, " ")
			float := strings.Contains(key, "float")
			rec.put(key, cliCase(in, args), float)
		}
	}
	rec.put("cli/bad/garbage/--ppm", cliCase(input{data: []byte("garbage")}, []string{"--ppm"}), false)
	rec.put("cli/bad/unknown-dct", cliCase(small[0], []string{"--dct", "bogus"}), false)
	rec.put("cli/bad/scale", cliCase(small[0], []string{"--scale", "x/y"}), false)

	// codec facade (stdlib pixels are not pinned, only layout and routing).
	codecInputs := map[string]bool{
		"behavior/base_420": true, "behavior/base_444": true, "behavior/prog_420": true, "behavior/arith_420": true,
		"behavior/gray": true, "behavior/cmyk_pillow": true, "cmyk/t2_ids1234": true, "cmyk/t0_cmyk_ids": true,
		"cmyk/no_adobe_marker": true, "behavior/tiny_1x1": true,
	}
	chains := map[string][]codec.Backend{
		"djpeg":        {codec.BackendDjpeg},
		"stdlib":       {codec.BackendStdlib},
		"stdlib+djpeg": {codec.BackendStdlib, codec.BackendDjpeg},
	}
	for _, in := range small {
		if !codecInputs[in.name] {
			continue
		}
		for cname, backends := range chains {
			rec.put("codec/"+in.name+"/"+cname+"/default", codecCase(in, backends, nil), false)
			rec.put("codec/"+in.name+"/"+cname+"/scale_1_2", codecCase(in, backends, []djpeg.Option{djpeg.WithScale(1, 2)}), false)
			rec.put("codec/"+in.name+"/"+cname+"/gray", codecCase(in, backends, []djpeg.Option{djpeg.WithGrayscaleOutput()}), false)
		}
	}
	return rec
}

func TestBehaviorGolden(t *testing.T) {
	rec := collectBehavior(t)

	if *updateGolden {
		if runtime.GOARCH != "amd64" {
			t.Fatalf("golden values must be recorded on amd64 (float-sensitive cases); this is %s", runtime.GOARCH)
		}
		keys := make([]string, 0, len(rec.mu))
		for k := range rec.mu {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b bytes.Buffer
		b.WriteString("{\n")
		for i, k := range keys {
			kj, _ := json.Marshal(k)
			vj, _ := json.Marshal(rec.mu[k])
			sep := ","
			if i == len(keys)-1 {
				sep = ""
			}
			fmt.Fprintf(&b, "  %s: %s%s\n", kj, vj, sep)
		}
		b.WriteString("}\n")
		if err := os.WriteFile(goldenPath, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %d golden entries to %s", len(keys), goldenPath)
		return
	}

	raw, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden: %v (run with -update-golden to create it)", err)
	}
	var want map[string]string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}

	var diffs []string
	for k, got := range rec.mu {
		if rec.skipped[k] && runtime.GOARCH != "amd64" {
			continue
		}
		w, ok := want[k]
		switch {
		case !ok:
			diffs = append(diffs, fmt.Sprintf("NEW     %s\n    got  %s", k, got))
		case w != got:
			diffs = append(diffs, fmt.Sprintf("CHANGED %s\n    want %s\n    got  %s", k, w, got))
		}
	}
	for k := range want {
		if _, ok := rec.mu[k]; !ok {
			diffs = append(diffs, "MISSING "+k)
		}
	}
	sort.Strings(diffs)
	if len(diffs) > 0 {
		show := diffs
		if len(show) > 25 {
			show = show[:25]
		}
		t.Fatalf("%d behavior difference(s) from golden (showing %d):\n%s\n\nIf intentional, review and run: go test ./tests -run TestBehaviorGolden -update-golden",
			len(diffs), len(show), strings.Join(show, "\n"))
	}
	t.Logf("%d behavior cases match golden", len(rec.mu))
}

// TestBehaviorGoldenDeterministic guards the harness itself: two collections
// in one process must agree, otherwise the golden file would be flaky.
func TestBehaviorGoldenDeterministic(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	a := collectBehavior(t)
	b := collectBehavior(t)
	for k, v := range a.mu {
		if b.mu[k] != v {
			t.Fatalf("non-deterministic case %s:\n  first  %s\n  second %s", k, v, b.mu[k])
		}
	}
}
