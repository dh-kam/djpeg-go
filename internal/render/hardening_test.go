package render

import (
	"bytes"
	"testing"

	"github.com/dh-kam/djpeg-go/internal/colorconv"
	"github.com/dh-kam/djpeg-go/internal/domain"
)

func TestBigGamutYCCExtremesDoNotPanic(t *testing.T) {
	for _, fancy := range []bool{false, true} {
		cfg := Config{
			JPEGColorSpace: domain.CSBGYCC, OutColorSpace: domain.CSRGB,
			NumComponents: 3, OutputComponents: 3, OutputWidth: 8,
			MaxHSampFactor: 2, MaxVSampFactor: 2, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
			CompInfo: []Component{
				{HSampFactor: 2, VSampFactor: 2, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 8, DownsampledHeight: 2},
				{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 4, DownsampledHeight: 1},
				{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 4, DownsampledHeight: 1},
			},
			FancyUpsampling: fancy,
		}
		rd := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
		// Extreme low (0, 0, 0) produces CbB[0] = -454; extreme high (255, 255, 255) produces +451.
		y := plane([]byte{0, 255, 0, 255, 0, 255, 0, 255})
		cb := plane([]byte{0, 255, 0, 255})
		cr := plane([]byte{0, 255, 255, 0})
		out := make([]byte, 24)
		rd.Row([][][]byte{y, cb, cr}, 0, out)
		if !fancy {
			// Pixel 0: Y=0, Cb=0, Cr=0 -> all channels clamped to 0.
			if out[0] != 0 || out[1] != 255 || out[2] != 0 {
				t.Fatalf("BGYCC(0,0,0) = %v, want [0 255 0]", out[:3])
			}
		}
	}
}

func TestAsymmetricChromaAndSubsampledYDoNotPanic(t *testing.T) {
	// Asymmetric Cb (2x1) vs Cr (1x1) with Y (2x2), and subsampled Y (1x1) with Cb/Cr (2x2).
	cases := []struct {
		name   string
		comps  []Component
		planes [][][]byte
		outCS  domain.ColorSpace
		outCh  int
	}{
		{
			name: "asymmetric_cb_cr",
			comps: []Component{
				{HSampFactor: 2, VSampFactor: 2, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 4, DownsampledHeight: 2},
				{HSampFactor: 2, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 4, DownsampledHeight: 1},
				{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 2, DownsampledHeight: 1},
			},
			planes: [][][]byte{
				plane([]byte{100, 110, 120, 130}, []byte{100, 110, 120, 130}),
				plane([]byte{128, 128, 128, 128}),
				plane([]byte{128, 200}),
			},
			outCS: domain.CSRGB, outCh: 3,
		},
		{
			name: "subsampled_y_rgb",
			comps: []Component{
				{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 2, DownsampledHeight: 1},
				{HSampFactor: 2, VSampFactor: 2, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 4, DownsampledHeight: 2},
				{HSampFactor: 2, VSampFactor: 2, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 4, DownsampledHeight: 2},
			},
			planes: [][][]byte{
				plane([]byte{50, 200}),
				plane([]byte{128, 128, 128, 128}, []byte{128, 128, 128, 128}),
				plane([]byte{128, 128, 128, 128}, []byte{128, 128, 128, 128}),
			},
			outCS: domain.CSRGB, outCh: 3,
		},
		{
			name: "subsampled_y_gray",
			comps: []Component{
				{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 2, DownsampledHeight: 1},
				{HSampFactor: 2, VSampFactor: 2, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 4, DownsampledHeight: 2},
				{HSampFactor: 2, VSampFactor: 2, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 4, DownsampledHeight: 2},
			},
			planes: [][][]byte{
				plane([]byte{50, 200}),
				plane([]byte{128, 128, 128, 128}, []byte{128, 128, 128, 128}),
				plane([]byte{128, 128, 128, 128}, []byte{128, 128, 128, 128}),
			},
			outCS: domain.CSGrayScale, outCh: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{
				JPEGColorSpace: domain.CSYCbCr, OutColorSpace: tc.outCS,
				NumComponents: 3, OutputComponents: tc.outCh, OutputWidth: 4,
				MaxHSampFactor: 2, MaxVSampFactor: 2, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
				CompInfo: tc.comps, FancyUpsampling: true,
			}
			rd := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
			out := make([]byte, 4*tc.outCh)
			rd.Row(tc.planes, 0, out)
			rd.Row(tc.planes, 1, out)
			if tc.name == "subsampled_y_gray" {
				want := []byte{50, 50, 200, 200}
				if !bytes.Equal(out, want) {
					t.Fatalf("out = %v, want %v", out, want)
				}
			}
		})
	}
}

func TestRational3To2SamplingMapsAcrossFullRow(t *testing.T) {
	// Y = 3x1 (6 samples), Cb/Cr = 2x1 (4 samples).
	cfg := Config{
		JPEGColorSpace: domain.CSYCbCr, OutColorSpace: domain.CSRGB,
		NumComponents: 3, OutputComponents: 3, OutputWidth: 6,
		MaxHSampFactor: 3, MaxVSampFactor: 1, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
		CompInfo: []Component{
			{HSampFactor: 3, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 6, DownsampledHeight: 1},
			{HSampFactor: 2, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 4, DownsampledHeight: 1},
			{HSampFactor: 2, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 4, DownsampledHeight: 1},
		},
	}
	rd := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
	y := plane([]byte{100, 100, 100, 100, 100, 100})
	cb := plane([]byte{128, 128, 128, 255}) // col 3 has high Cb -> blue at output col 5 ((5*2)/3 == 3)
	cr := plane([]byte{128, 128, 128, 128})
	out := make([]byte, 18)
	rd.Row([][][]byte{y, cb, cr}, 0, out)
	if out[5*3+2] <= 100 {
		t.Fatalf("expected 3:2 rational mapping to reach chroma col 3 at pixel 5, got RGB=%v", out[15:18])
	}
}

func TestCMYKToGrayscaleNotShadowedByCopyLuma(t *testing.T) {
	// OutputComponents == 1 with NumComponents == 4 must run four-component CMYK->Gray, not copyLuma.
	cfg := Config{
		JPEGColorSpace: domain.CSCMYK, OutColorSpace: domain.CSGrayScale,
		NumComponents: 4, OutputComponents: 1, OutputWidth: 2,
		MaxHSampFactor: 1, MaxVSampFactor: 1, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
		CompInfo: []Component{
			{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8},
			{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8},
			{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8},
			{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8},
		},
	}
	rd := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
	out := make([]byte, 2)
	// Non-Adobe CMYK: pixel 0 is pure red (C=0,M=255,Y=255,K=0 -> gray 76), pixel 1 pure green (gray 150).
	rd.Row([][][]byte{
		plane([]byte{0, 255}),
		plane([]byte{255, 0}),
		plane([]byte{255, 255}),
		plane([]byte{0, 0}),
	}, 0, out)
	if !bytes.Equal(out, []byte{76, 150}) {
		t.Fatalf("CMYK->Gray = %v, want [76 150]", out)
	}

	// Adobe inverted CMYK: white is (255, 255, 255, 255) -> RGB (255, 255, 255) -> gray 255;
	// pure red is (255, 0, 0, 255) -> RGB (255, 0, 0) -> gray 76.
	cfg.SawAdobeMarker = true
	rdAdobe := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
	rdAdobe.Row([][][]byte{
		plane([]byte{255, 255}),
		plane([]byte{255, 0}),
		plane([]byte{255, 0}),
		plane([]byte{255, 255}),
	}, 0, out)
	if !bytes.Equal(out, []byte{255, 76}) {
		t.Fatalf("Adobe CMYK->Gray = %v, want [255 76]", out)
	}
}

func TestSubsampledRGBRedChannelUpsampled(t *testing.T) {
	cfg := Config{
		JPEGColorSpace: domain.CSRGB, OutColorSpace: domain.CSRGB,
		NumComponents: 3, OutputComponents: 3, OutputWidth: 4,
		MaxHSampFactor: 2, MaxVSampFactor: 1, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
		CompInfo: []Component{
			{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 2, DownsampledHeight: 1},
			{HSampFactor: 2, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 4, DownsampledHeight: 1},
			{HSampFactor: 2, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 4, DownsampledHeight: 1},
		},
	}
	rd := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
	out := make([]byte, 12)
	rd.Row([][][]byte{
		plane([]byte{10, 200}),
		plane([]byte{1, 2, 3, 4}),
		plane([]byte{5, 6, 7, 8}),
	}, 0, out)
	want := []byte{10, 1, 5, 10, 2, 6, 200, 3, 7, 200, 4, 8}
	if !bytes.Equal(out, want) {
		t.Fatalf("subsampled RGB = %v, want %v", out, want)
	}
}

func TestCMYKFancyH2V2IgnoresPaddingOnOddWidth(t *testing.T) {
	// Width = 7 -> downsampled chroma width = 4, stored in an 8-wide padded buffer with poisoned padding.
	cfg := Config{
		JPEGColorSpace: domain.CSCMYK, OutColorSpace: domain.CSCMYK,
		NumComponents: 4, OutputComponents: 4, OutputWidth: 7,
		MaxHSampFactor: 2, MaxVSampFactor: 2, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
		CompInfo: []Component{
			{HSampFactor: 2, VSampFactor: 2, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 7, DownsampledHeight: 2},
			{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 4, DownsampledHeight: 1},
			{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 4, DownsampledHeight: 1},
			{HSampFactor: 2, VSampFactor: 2, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 7, DownsampledHeight: 2},
		},
		FancyUpsampling: true,
	}
	rd := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
	full := plane([]byte{100, 100, 100, 100, 100, 100, 100, 255}, []byte{100, 100, 100, 100, 100, 100, 100, 255})
	// Real chroma is constant 50; padding columns 4..7 and row 1 are poisoned with 250.
	sub := plane([]byte{50, 50, 50, 50, 250, 250, 250, 250}, []byte{250, 250, 250, 250, 250, 250, 250, 250})
	out := make([]byte, 7*4)
	rd.Row([][][]byte{full, sub, sub, full}, 1, out)
	for col := 0; col < 7; col++ {
		if out[col*4+1] != 50 || out[col*4+2] != 50 {
			t.Fatalf("col %d corrupted by block padding: got M=%d Y=%d, want 50", col, out[col*4+1], out[col*4+2])
		}
	}
}

func TestHardeningRenderNilTablesShortBuffersAndNegativeCoordsNoPanic(t *testing.T) {
	// 1. Fancy YCC converters with missing/short chroma planes and short outputRow.
	for _, tc := range []struct {
		name string
		h, v int
	}{
		{"h2v2", 2, 2},
		{"h2v1", 2, 1},
		{"h1v2", 1, 2},
	} {
		t.Run("fancy_"+tc.name, func(t *testing.T) {
			comps := []Component{
				{HSampFactor: tc.h, VSampFactor: tc.v, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 16, DownsampledHeight: 16},
				{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 8, DownsampledHeight: 8},
				{HSampFactor: 1, VSampFactor: 1, DCHScaledSize: 8, DCVScaledSize: 8, DownsampledWidth: 8, DownsampledHeight: 8},
			}
			cfg := Config{
				JPEGColorSpace:    domain.CSYCbCr,
				OutColorSpace:     domain.CSRGB,
				NumComponents:     3,
				OutputComponents:  3,
				OutputWidth:       16,
				MaxHSampFactor:    tc.h,
				MaxVSampFactor:    tc.v,
				MinDCTHScaledSize: 8,
				MinDCTVScaledSize: 8,
				CompInfo:          comps,
				FancyUpsampling:   true,
			}
			// Also test nil tables and mutating caller CompInfo slice after New.
			rd := New(cfg, nil)
			comps[1].DownsampledWidth = 999999
			out := make([]byte, 16*3)
			yPlane := [][]byte{make([]byte, 16)}
			// Missing chroma planes (planes[:1]) must not panic.
			rd.Row([][][]byte{yPlane}, 0, out)
			// Zero logical plane height in RowWindow must not panic.
			rd.RowWindow([][][]byte{yPlane, yPlane, yPlane}, []int{16, 0, 0}, 0, out)
			// Short chroma rows must not panic.
			shortChroma := [][]byte{make([]byte, 2)}
			rd.Row([][][]byte{yPlane, shortChroma, shortChroma}, 0, out)
			// Short outputRow must not panic.
			rd.Row([][][]byte{yPlane, yPlane, yPlane}, 0, make([]byte, 1))
			// Negative rowGroup must not panic.
			rd.Row([][][]byte{yPlane, yPlane, yPlane}, -5, out)
		})
	}

	// 2. Empty/nil tables + mismatched selectConverter/NewTablesFor + negative OutputWidth + short outputRow.
	cfgs := []Config{
		{JPEGColorSpace: domain.CSGrayScale, OutColorSpace: domain.CSGrayScale, NumComponents: 1, OutputComponents: 1, OutputWidth: -1},
		{JPEGColorSpace: domain.CSBGRGB, OutColorSpace: domain.CSRGB, NumComponents: 3, OutputComponents: 3, OutputWidth: 4, MaxHSampFactor: 1, MaxVSampFactor: 1, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8, CompInfo: []Component{{1, 1, 8, 8, 4, 4}, {1, 1, 8, 8, 4, 4}, {1, 1, 8, 8, 4, 4}}},
		{JPEGColorSpace: domain.CSRGB, OutColorSpace: domain.CSRGB, NumComponents: 3, OutputComponents: 1, OutputWidth: 4, MaxHSampFactor: 1, MaxVSampFactor: 1, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8, CompInfo: []Component{{1, 1, 8, 8, 4, 4}, {1, 1, 8, 8, 4, 4}, {1, 1, 8, 8, 4, 4}}},
		{JPEGColorSpace: domain.CSRGB, OutColorSpace: domain.CSRGB, NumComponents: 3, OutputComponents: 3, OutputWidth: 4, MaxHSampFactor: 1, MaxVSampFactor: 1, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8, CompInfo: []Component{{1, 1, 8, 8, 4, 4}, {1, 1, 8, 8, 4, 4}, {1, 1, 8, 8, 4, 4}}},
		{JPEGColorSpace: domain.CSYCbCr, OutColorSpace: domain.CSYCbCr, NumComponents: 3, OutputComponents: 3, OutputWidth: 4, MaxHSampFactor: 1, MaxVSampFactor: 1, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8, CompInfo: []Component{{1, 1, 8, 8, 4, 4}, {1, 1, 8, 8, 4, 4}, {1, 1, 8, 8, 4, 4}}},
		{JPEGColorSpace: domain.CSYCCK, OutColorSpace: domain.CSCMYK, NumComponents: 4, OutputComponents: 4, OutputWidth: 4, MaxHSampFactor: 1, MaxVSampFactor: 1, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8, CompInfo: []Component{{1, 1, 8, 8, 4, 4}, {1, 1, 8, 8, 4, 4}, {1, 1, 8, 8, 4, 4}, {1, 1, 8, 8, 4, 4}}},
		{JPEGColorSpace: domain.CSYCCK, OutColorSpace: domain.CSCMYK, NumComponents: 4, OutputComponents: 4, OutputWidth: -2},
	}
	p4 := [][]byte{{10, 20, 30, 40}}
	planes4 := [][][]byte{p4, p4, p4, p4}
	for i, cfg := range cfgs {
		rd := New(cfg, colorconv.NewTables(cfg.JPEGColorSpace, cfg.OutColorSpace))
		rd.Row(planes4, 0, make([]byte, 1))
		rd.Row(planes4, 0, make([]byte, 32))
		rd.Row(planes4, -3, make([]byte, 32))
		_ = i
	}

	// 3. Stale scratch must be zeroed when componentIndex is out of bounds.
	rd := New(Config{
		JPEGColorSpace: domain.CSRGB, OutColorSpace: domain.CSRGB,
		NumComponents: 3, OutputComponents: 3, OutputWidth: 4,
		MaxHSampFactor: 1, MaxVSampFactor: 1, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
		CompInfo: []Component{{1, 1, 8, 8, 4, 1}, {1, 1, 8, 8, 4, 1}, {1, 1, 8, 8, 4, 1}},
	}, nil)
	dst := []int{99, 99, 99, 99}
	rd.planes = [][][]byte{p4}
	rd.upsampleComponentToInt(2, 0, dst)
	for idx, v := range dst {
		if v != 0 {
			t.Fatalf("dst[%d] = %d, want 0 (stale scratch leaked)", idx, v)
		}
	}

	// 4. ScratchBytes accounts for fancy vScratch on RGB->Gray and subsampled Y->Gray.
	rdRGBGray := New(Config{
		JPEGColorSpace: domain.CSRGB, OutColorSpace: domain.CSGrayScale,
		NumComponents: 3, OutputComponents: 1, OutputWidth: 100,
		FancyUpsampling: true, DisableChromaIDCTScaling: true,
		MaxHSampFactor: 2, MaxVSampFactor: 2, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
		CompInfo: []Component{{2, 2, 8, 8, 100, 100}, {1, 1, 8, 8, 50, 50}, {1, 1, 8, 8, 50, 50}},
	}, nil)
	if got, want := rdRGBGray.ScratchBytes(), int64(3*100+102)*8; got != want {
		t.Fatalf("RGB->Gray fancy ScratchBytes = %d, want %d", got, want)
	}
	rdSubYGray := New(Config{
		JPEGColorSpace: domain.CSYCbCr, OutColorSpace: domain.CSGrayScale,
		NumComponents: 3, OutputComponents: 1, OutputWidth: 100,
		FancyUpsampling: true, DisableChromaIDCTScaling: true,
		MaxHSampFactor: 2, MaxVSampFactor: 2, MinDCTHScaledSize: 8, MinDCTVScaledSize: 8,
		CompInfo: []Component{{1, 1, 8, 8, 50, 50}, {2, 2, 8, 8, 100, 100}, {2, 2, 8, 8, 100, 100}},
	}, nil)
	if got, want := rdSubYGray.ScratchBytes(), int64(100+102)*8; got != want {
		t.Fatalf("subsampled Y->Gray fancy ScratchBytes = %d, want %d", got, want)
	}
}
