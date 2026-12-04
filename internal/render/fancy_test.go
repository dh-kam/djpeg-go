package render

import (
	"math/rand"
	"testing"

	"github.com/dh-kam/djpeg-go/internal/colorconv"
	"github.com/dh-kam/djpeg-go/internal/domain"
)

// The reference functions below transcribe the per-pixel definition of the
// libjpeg fancy upsamplers, independently of the row-oriented implementation.

func at(rows [][]byte, r, c int) int { return int(rows[r][c]) }

// refH2V2 returns the upsampled value of chroma plane rows at output pixel
// (x, y) for an image whose chroma plane is w x h real samples.
func refH2V2(rows [][]byte, w, h, x, y int) int {
	cr := y / 2
	far := cr - 1
	if y&1 == 1 {
		far = cr + 1
	}
	if far < 0 {
		far = 0
	}
	if far > h-1 {
		far = h - 1
	}
	colsum := func(c int) int { return at(rows, cr, c)*3 + at(rows, far, c) }
	c := x / 2
	this := colsum(c)
	if x&1 == 0 { // left output sample of chroma column c
		if c == 0 {
			return (this*4 + 8) >> 4
		}
		return (this*3 + colsum(c-1) + 8) >> 4
	}
	if c == w-1 {
		return (this*4 + 7) >> 4
	}
	return (this*3 + colsum(c+1) + 7) >> 4
}

func refH2V1(rows [][]byte, w, y, x int) int {
	c := x / 2
	v := at(rows, y, c)
	if x&1 == 0 {
		if c == 0 {
			return v
		}
		return (v*3 + at(rows, y, c-1) + 1) >> 2
	}
	if c == w-1 {
		return v
	}
	return (v*3 + at(rows, y, c+1) + 2) >> 2
}

func refH1V2(rows [][]byte, h, x, y int) int {
	cr := y / 2
	far, bias := cr-1, 1
	if y&1 == 1 {
		far, bias = cr+1, 2
	}
	if far < 0 {
		far = 0
	}
	if far > h-1 {
		far = h - 1
	}
	return (at(rows, cr, x)*3 + at(rows, far, x) + bias) >> 2
}

// paddedPlane builds a w x h plane stored in a padded (pw x ph) buffer whose
// padding holds values a correct filter must never read.
func paddedPlane(rnd *rand.Rand, w, h, pw, ph int) [][]byte {
	rows := make([][]byte, ph)
	for r := range rows {
		rows[r] = make([]byte, pw)
		for c := range rows[r] {
			if r < h && c < w {
				rows[r][c] = byte(rnd.Intn(256))
			} else {
				rows[r][c] = byte(rnd.Intn(256)) // poison
			}
		}
	}
	return rows
}

func lumaPlane(rnd *rand.Rand, w, h int) [][]byte {
	rows := make([][]byte, h)
	for r := range rows {
		rows[r] = make([]byte, w)
		for c := range rows[r] {
			rows[r][c] = byte(rnd.Intn(256))
		}
	}
	return rows
}

func fancyConfig(width, height, hs, vs int) Config {
	cw, ch := (width+hs-1)/hs, (height+vs-1)/vs
	comp := Component{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: cw, DownsampledHeight: ch}
	return Config{
		JPEGColorSpace: domain.CSYCbCr, OutColorSpace: domain.CSRGB,
		NumComponents: 3, OutputComponents: 3, OutputWidth: width,
		MaxHSampFactor: hs, MaxVSampFactor: vs, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
		CompInfo: []Component{
			{HSampFactor: hs, VSampFactor: vs, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: width, DownsampledHeight: height},
			comp, comp,
		},
		FancyUpsampling: true,
	}
}

func checkFancy(t *testing.T, hs, vs int, ref func(rows [][]byte, w, h, x, y int) int) {
	t.Helper()
	rnd := rand.New(rand.NewSource(int64(hs*10 + vs)))
	for _, size := range [][2]int{{9, 7}, {16, 16}, {17, 15}, {33, 4}, {6, 5}, {5, 9}} {
		width, height := size[0], size[1]
		cfg := fancyConfig(width, height, hs, vs)
		cw, ch := cfg.CompInfo[1].DownsampledWidth, cfg.CompInfo[1].DownsampledHeight
		// padded buffers like the block structure would leave behind
		pw, ph := (cw+7)/8*8+8, (ch+7)/8*8+8
		y := lumaPlane(rnd, width, height)
		cb := paddedPlane(rnd, cw, ch, pw, ph)
		cr := paddedPlane(rnd, cw, ch, pw, ph)
		tb := colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace)
		rd := New(cfg, tb)
		out := make([]byte, width*3)
		for row := 0; row < height; row++ {
			rd.Row([][][]byte{y, cb, cr}, row, out)
			for x := 0; x < width; x++ {
				cbv := ref(cb, cw, ch, x, row)
				crv := ref(cr, cw, ch, x, row)
				want := make([]byte, 3)
				plain := New(cfg, tb)
				plain.putRGB(want, 0, int(y[row][x]), cbv, crv)
				if got := out[x*3 : x*3+3]; got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
					t.Fatalf("%dx%d (x=%d,y=%d): got %v want %v", width, height, x, row, got, want)
				}
			}
		}
	}
}

func TestFancyH2V2MatchesDefinitionAndIgnoresPadding(t *testing.T) {
	checkFancy(t, 2, 2, refH2V2)
}

func TestFancyH2V1MatchesDefinitionAndIgnoresPadding(t *testing.T) {
	checkFancy(t, 2, 1, func(rows [][]byte, w, h, x, y int) int { return refH2V1(rows, w, y, x) })
}

func TestFancyH1V2MatchesDefinitionAndIgnoresPadding(t *testing.T) {
	checkFancy(t, 1, 2, func(rows [][]byte, w, h, x, y int) int { return refH1V2(rows, h, x, y) })
}

func TestNarrowChromaFallsBackToReplication(t *testing.T) {
	// libjpeg only uses the horizontal triangle filters with more than two
	// real chroma columns.
	cfg := fancyConfig(4, 4, 2, 2)
	if fancyChroma(&cfg) != fancyNone {
		t.Fatalf("2 chroma columns must not select a fancy filter, got %v", fancyChroma(&cfg))
	}
	cfg = fancyConfig(6, 4, 2, 2)
	if fancyChroma(&cfg) != fancyH2V2 {
		t.Fatalf("3 chroma columns must select h2v2, got %v", fancyChroma(&cfg))
	}
}
