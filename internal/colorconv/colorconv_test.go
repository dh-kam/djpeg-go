package colorconv

import (
	"testing"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

func TestYCCTablesMatchLibjpegFormulas(t *testing.T) {
	tb := NewTables(domain.CSYCbCr, domain.CSRGB)
	for i := 0; i <= 255; i++ {
		x := i - 128
		wantR := (int(fix(1.402))*x + oneHalf) >> scaleBits
		wantB := (int(fix(1.772))*x + oneHalf) >> scaleBits
		if tb.CrR[i] != wantR || tb.CbB[i] != wantB {
			t.Fatalf("i=%d: CrR=%d/%d CbB=%d/%d", i, tb.CrR[i], wantR, tb.CbB[i], wantB)
		}
		if tb.CrG[i] != -int(fix(0.714136286))*x || tb.CbG[i] != -int(fix(0.344136286))*x+oneHalf {
			t.Fatalf("i=%d: green tables differ", i)
		}
	}
	// Neutral chroma maps to no color shift.
	if tb.CrR[128] != 0 || tb.CbB[128] != 0 {
		t.Fatalf("neutral chroma shifts: %d %d", tb.CrR[128], tb.CbB[128])
	}
	// Spot values from jdcolor.c: Cr=255 -> +178, Cb=255 -> +225, Cr=0 -> -179, Cb=0 -> -227.
	if tb.CrR[255] != 178 || tb.CbB[255] != 225 || tb.CrR[0] != -179 || tb.CbB[0] != -227 {
		t.Fatalf("spot values: %d %d %d %d", tb.CrR[255], tb.CbB[255], tb.CrR[0], tb.CbB[0])
	}
}

func TestBigGamutTablesUseDoubleCoefficients(t *testing.T) {
	std := NewTables(domain.CSYCbCr, domain.CSRGB)
	bg := NewTables(domain.CSBGYCC, domain.CSRGB)
	for _, i := range []int{0, 64, 200, 255} {
		if d := bg.CrR[i] - 2*std.CrR[i]; d < -2 || d > 2 {
			t.Fatalf("CrR[%d]: bg=%d std=%d", i, bg.CrR[i], std.CrR[i])
		}
		if d := bg.CbB[i] - 2*std.CbB[i]; d < -2 || d > 2 {
			t.Fatalf("CbB[%d]: bg=%d std=%d", i, bg.CbB[i], std.CbB[i])
		}
	}
	if len(bg.CrR) != 256 || len(bg.CbG) != 256 {
		t.Fatal("big gamut tables must be fully allocated")
	}
}

func TestRGBLumaTables(t *testing.T) {
	tb := NewTables(domain.CSRGB, domain.CSGrayScale)
	if tb.CrR != nil {
		t.Fatal("RGB to gray must not build chroma tables")
	}
	y := func(r, g, b int) int { return int(tb.RY[r]+tb.GY[g]+tb.BY[b]) >> scaleBits }
	if y(0, 0, 0) != 0 || y(255, 255, 255) != 255 {
		t.Fatalf("luma extremes: %d %d", y(0, 0, 0), y(255, 255, 255))
	}
	if y(255, 0, 0) != 76 || y(0, 255, 0) != 150 || y(0, 0, 255) != 29 {
		t.Fatalf("luma weights: %d %d %d", y(255, 0, 0), y(0, 255, 0), y(0, 0, 255))
	}
}

func TestTableSelection(t *testing.T) {
	type spaces = struct{ jpeg, out domain.ColorSpace }
	wantYCC := map[spaces]bool{
		{domain.CSYCbCr, domain.CSRGB}:      true,
		{domain.CSBGYCC, domain.CSRGB}:      true,
		{domain.CSYCCK, domain.CSCMYK}:      true,
		{domain.CSYCCK, domain.CSRGB}:       true,
		{domain.CSYCCK, domain.CSGrayScale}: true,
	}
	wantLuma := map[spaces]bool{
		{domain.CSRGB, domain.CSGrayScale}:   true,
		{domain.CSBGRGB, domain.CSGrayScale}: true,
	}
	all := []domain.ColorSpace{domain.CSUnknown, domain.CSGrayScale, domain.CSRGB, domain.CSYCbCr, domain.CSCMYK, domain.CSYCCK, domain.CSBGRGB, domain.CSBGYCC}
	for _, j := range all {
		for _, o := range all {
			tb := NewTables(j, o)
			jj, oo := domain.NormalizeConversion(j, o)
			if got := tb.CrR != nil; got != wantYCC[spaces{jj, oo}] {
				t.Errorf("%v->%v: chroma tables built=%v", j, o, got)
			}
			if got := tb.RY != nil; got != wantLuma[spaces{jj, oo}] {
				t.Errorf("%v->%v: luma tables built=%v", j, o, got)
			}
		}
	}
}
