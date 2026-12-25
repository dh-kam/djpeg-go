package render

import (
	"bytes"
	"math/rand"
	"testing"

	"github.com/dh-kam/djpeg-go/internal/colorconv"
	"github.com/dh-kam/djpeg-go/internal/domain"
)

func plane(rows ...[]byte) [][]byte { return rows }

func ycc420Config(width int, fancy bool) Config {
	return Config{
		JPEGColorSpace: domain.CSYCbCr, OutColorSpace: domain.CSRGB,
		NumComponents: 3, OutputComponents: 3, OutputWidth: width,
		MaxHSampFactor: 2, MaxVSampFactor: 2, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
		CompInfo: []Component{
			{HSampFactor: 2, VSampFactor: 2, DCHScaledSize: 8, DCVScaledSize: 8},
			{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8},
			{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8},
		},
		FancyUpsampling: fancy,
	}
}

func TestGrayscaleCopiesLuma(t *testing.T) {
	cfg := Config{
		JPEGColorSpace: domain.CSGrayScale, OutColorSpace: domain.CSGrayScale,
		NumComponents: 1, OutputComponents: 1, OutputWidth: 4,
		MaxHSampFactor: 1, MaxVSampFactor: 1, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
		CompInfo: []Component{{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8}},
	}
	rd := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
	out := make([]byte, 4)
	rd.Row([][][]byte{plane([]byte{10, 20, 30, 40})}, 0, out)
	if !bytes.Equal(out, []byte{10, 20, 30, 40}) {
		t.Fatalf("out = %v", out)
	}
}

func TestGrayToRGBReplicates(t *testing.T) {
	cfg := Config{
		JPEGColorSpace: domain.CSGrayScale, OutColorSpace: domain.CSRGB,
		NumComponents: 1, OutputComponents: 3, OutputWidth: 2,
		MaxHSampFactor: 1, MaxVSampFactor: 1, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
		CompInfo: []Component{{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8}},
	}
	rd := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
	out := make([]byte, 6)
	rd.Row([][][]byte{plane([]byte{7, 200})}, 0, out)
	if !bytes.Equal(out, []byte{7, 7, 7, 200, 200, 200}) {
		t.Fatalf("out = %v", out)
	}
}

func TestNeutralChromaGivesGrayRGB(t *testing.T) {
	cfg := ycc420Config(4, false)
	rd := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
	y := plane([]byte{0, 64, 128, 255}, []byte{0, 64, 128, 255})
	c := plane([]byte{128, 128}, []byte{128, 128})
	out := make([]byte, 12)
	rd.Row([][][]byte{y, c, c}, 0, out)
	want := []byte{0, 0, 0, 64, 64, 64, 128, 128, 128, 255, 255, 255}
	if !bytes.Equal(out, want) {
		t.Fatalf("out = %v, want %v", out, want)
	}
}

func TestNearestUpsamplingReplicatesChroma(t *testing.T) {
	cfg := ycc420Config(4, false)
	rd := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
	y := plane([]byte{100, 100, 100, 100}, []byte{100, 100, 100, 100})
	cb := plane([]byte{128, 255}, []byte{128, 255})
	cr := plane([]byte{128, 128}, []byte{128, 128})
	out := make([]byte, 12)
	rd.Row([][][]byte{y, cb, cr}, 0, out)
	// Pixels 0,1 share chroma column 0 and pixels 2,3 share column 1.
	if !bytes.Equal(out[0:3], out[3:6]) || !bytes.Equal(out[6:9], out[9:12]) {
		t.Fatalf("chroma not replicated pairwise: %v", out)
	}
	if bytes.Equal(out[0:3], out[6:9]) {
		t.Fatalf("different chroma columns gave identical pixels: %v", out)
	}
}

func TestFancyUpsamplingBlendsNeighbours(t *testing.T) {
	cfg := ycc420Config(8, true)
	for i := 1; i <= 2; i++ {
		cfg.CompInfo[i].DownsampledWidth, cfg.CompInfo[i].DownsampledHeight = 4, 2
	}
	rd := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
	y := plane(bytes.Repeat([]byte{100}, 8), bytes.Repeat([]byte{100}, 8))
	cb := plane([]byte{128, 128, 255, 255}, []byte{128, 128, 255, 255})
	cr := plane([]byte{128, 128, 128, 128}, []byte{128, 128, 128, 128})
	fancyRow := make([]byte, 24)
	rd.Row([][][]byte{y, cb, cr}, 0, fancyRow)
	nearest := make([]byte, 24)
	ncfg := cfg
	ncfg.FancyUpsampling = false
	New(ncfg, rd.tables).Row([][][]byte{y, cb, cr}, 0, nearest)
	if bytes.Equal(nearest, fancyRow) {
		t.Fatal("fancy upsampling must differ from replication at a chroma edge")
	}
	// Blue (Cb driven) steps up between chroma columns 1 and 2; the fancy filter
	// blends the neighbours, so a strictly intermediate value appears.
	lo, mid, hi := fancyRow[2], fancyRow[3*3+2], fancyRow[3*4+2]
	if !(lo < mid && mid < hi) {
		t.Fatalf("expected a blended blue value between %d and %d, got %d (row %v)", lo, hi, mid, fancyRow)
	}
}

func TestFourToOneChromaReplication(t *testing.T) {
	cfg := Config{
		JPEGColorSpace: domain.CSYCbCr, OutColorSpace: domain.CSRGB,
		NumComponents: 3, OutputComponents: 3, OutputWidth: 8,
		MaxHSampFactor: 4, MaxVSampFactor: 1, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
		CompInfo: []Component{
			{HSampFactor: 4, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8},
			{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8},
			{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8},
		},
	}
	rd := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
	y := plane(bytes.Repeat([]byte{100}, 8))
	cb := plane([]byte{128, 255})
	cr := plane([]byte{128, 128})
	out := make([]byte, 24)
	rd.Row([][][]byte{y, cb, cr}, 0, out) // must not read past the 2-sample chroma row
	for p := 1; p < 4; p++ {
		if !bytes.Equal(out[0:3], out[3*p:3*p+3]) {
			t.Fatalf("pixels 0..3 must share chroma: %v", out)
		}
		if !bytes.Equal(out[12:15], out[12+3*p:15+3*p]) {
			t.Fatalf("pixels 4..7 must share chroma: %v", out)
		}
	}
}

func TestBigGamutYCCUsesWideTables(t *testing.T) {
	std := Config{
		JPEGColorSpace: domain.CSYCbCr, OutColorSpace: domain.CSRGB,
		NumComponents: 3, OutputComponents: 3, OutputWidth: 1,
		MaxHSampFactor: 1, MaxVSampFactor: 1, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
		CompInfo: []Component{{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8}, {HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8}, {HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8}},
	}
	bg := std
	bg.JPEGColorSpace = domain.CSBGYCC
	in := [][][]byte{plane([]byte{100}), plane([]byte{128}), plane([]byte{160})}
	a, b := make([]byte, 3), make([]byte, 3)
	New(std, colorconv.NewTables(std.JPEGColorSpace, std.OutColorSpace)).Row(in, 0, a)
	New(bg, colorconv.NewTables(bg.JPEGColorSpace, bg.OutColorSpace)).Row(in, 0, b)
	if b[0] <= a[0] {
		t.Fatalf("big gamut red %d should exceed standard red %d for Cr > 128", b[0], a[0])
	}
}

func TestRowGroupSelectsRows(t *testing.T) {
	cfg := Config{
		JPEGColorSpace: domain.CSGrayScale, OutColorSpace: domain.CSGrayScale,
		NumComponents: 1, OutputComponents: 1, OutputWidth: 2,
		MaxHSampFactor: 1, MaxVSampFactor: 1, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
		CompInfo: []Component{{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8}},
	}
	rd := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
	planes := [][][]byte{plane([]byte{1, 2}, []byte{3, 4}, []byte{5, 6})}
	for row, want := range [][]byte{{1, 2}, {3, 4}, {5, 6}} {
		out := make([]byte, 2)
		rd.Row(planes, row, out)
		if !bytes.Equal(out, want) {
			t.Fatalf("row %d = %v, want %v", row, out, want)
		}
	}
}

// TestReplicateRowMatchesPerPixelConversion checks the chroma-reusing inner
// loop against converting every pixel through putRGB, including rows whose
// chroma plane is shorter than the luma width (the last sample is repeated).
func TestReplicateRowMatchesPerPixelConversion(t *testing.T) {
	rnd := rand.New(rand.NewSource(7))
	for _, hRatio := range []int{1, 2, 3, 4} {
		for _, width := range []int{1, 2, 3, 7, 8, 9, 16, 31, 64, 101} {
			for _, chromaLen := range []int{1, (width + hRatio - 1) / hRatio, (width+hRatio-1)/hRatio + 5} {
				cfg := fancyConfig(width, 1, 1, 1)
				tb := colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace)
				rd := New(cfg, tb)
				y := make([]byte, width+3)
				cb := make([]byte, chromaLen)
				cr := make([]byte, chromaLen)
				for i := range y {
					y[i] = byte(rnd.Intn(256))
				}
				for i := range cb {
					cb[i], cr[i] = byte(rnd.Intn(256)), byte(rnd.Intn(256))
				}
				got := make([]byte, width*3)
				rd.replicateRow(got, y, cb, cr, hRatio)
				want := make([]byte, width*3)
				for col := 0; col < width; col++ {
					c := col / hRatio
					if c >= len(cb) {
						c = len(cb) - 1
					}
					rd.putRGB(want, col, int(y[col]), int(cb[c]), int(cr[c]))
				}
				if !bytes.Equal(got, want) {
					t.Fatalf("hRatio=%d width=%d chromaLen=%d: replicateRow differs from putRGB", hRatio, width, chromaLen)
				}
			}
		}
	}
}

func TestRowWindowMatchesFullPlane(t *testing.T) {
	rnd := rand.New(rand.NewSource(42))
	cases := []struct {
		name          string
		width, height int
		hSamp, vSamp  int
		fancy         bool
		ringSlots     int
		rowsPerIMCU   int
		chromaStep    int
		lumaStep      int
	}{
		{"420_fancy_odd", 37, 49, 2, 2, true, 3, 16, 8, 16},
		{"420_nearest_odd", 37, 49, 2, 2, false, 1, 16, 8, 16},
		{"440_fancy_odd", 29, 35, 1, 2, true, 3, 16, 8, 16},
		{"422_fancy_odd", 31, 25, 2, 1, true, 1, 8, 8, 8},
		{"444_odd", 23, 27, 1, 1, true, 1, 8, 8, 8},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cw := (tc.width + tc.hSamp - 1) / tc.hSamp
			ch := (tc.height + tc.vSamp - 1) / tc.vSamp
			totalIMCU := (tc.height + tc.rowsPerIMCU - 1) / tc.rowsPerIMCU
			lumaRows := totalIMCU * tc.lumaStep
			chromaRows := totalIMCU * tc.chromaStep

			full := [][][]byte{
				make([][]byte, lumaRows),
				make([][]byte, chromaRows),
				make([][]byte, chromaRows),
			}
			for r := 0; r < lumaRows; r++ {
				row := make([]byte, tc.width+16)
				for i := range row {
					row[i] = byte(rnd.Intn(256))
				}
				full[0][r] = row
			}
			for p := 1; p <= 2; p++ {
				for r := 0; r < chromaRows; r++ {
					row := make([]byte, cw+16)
					for i := range row {
						row[i] = byte(rnd.Intn(256))
					}
					full[p][r] = row
				}
			}

			cfg := Config{
				JPEGColorSpace: domain.CSYCbCr, OutColorSpace: domain.CSRGB,
				NumComponents: 3, OutputComponents: 3, OutputWidth: tc.width,
				MaxHSampFactor: tc.hSamp, MaxVSampFactor: tc.vSamp,
				MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
				FancyUpsampling: tc.fancy,
				CompInfo: []Component{
					{HSampFactor: tc.hSamp, VSampFactor: tc.vSamp, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: tc.width, DownsampledHeight: tc.height},
					{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: cw, DownsampledHeight: ch},
					{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: cw, DownsampledHeight: ch},
				},
			}
			tb := colorconv.NewTablesFor(cfg.JPEGColorSpace, cfg.OutColorSpace, colorconv.ConstantsTurbo)
			rdFull := New(cfg, tb)
			rdWin := New(cfg, tb)

			ring := [][][]byte{
				make([][]byte, tc.ringSlots*tc.lumaStep),
				make([][]byte, tc.ringSlots*tc.chromaStep),
				make([][]byte, tc.ringSlots*tc.chromaStep),
			}
			heights := []int{lumaRows, chromaRows, chromaRows}
			lookahead := 0
			if tc.ringSlots == 3 {
				lookahead = 1
			}
			decoded := 0
			want := make([]byte, tc.width*3)
			got := make([]byte, tc.width*3)

			for y := 0; y < tc.height; y++ {
				need := y/tc.rowsPerIMCU + lookahead
				if need >= totalIMCU {
					need = totalIMCU - 1
				}
				for decoded <= need {
					for r := 0; r < tc.lumaStep; r++ {
						gr := decoded*tc.lumaStep + r
						ring[0][gr%len(ring[0])] = full[0][gr]
					}
					for p := 1; p <= 2; p++ {
						for r := 0; r < tc.chromaStep; r++ {
							gr := decoded*tc.chromaStep + r
							ring[p][gr%len(ring[p])] = full[p][gr]
						}
					}
					decoded++
				}
				rdFull.Row(full, y, want)
				rdWin.RowWindow(ring, heights, y, got)
				if !bytes.Equal(got, want) {
					t.Fatalf("row %d differs between RowWindow and full-plane Row", y)
				}
			}
		})
	}
}
