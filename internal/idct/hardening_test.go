package idct

import (
	"math"
	"testing"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

func TestRangeLimitClampsInsteadOfWrapping(t *testing.T) {
	rl := NewRangeLimitTable()
	for _, v := range []int{-10000, -1024, -500, -1, 0, domain.RangeSubset} {
		if got := rangeLimitGet(rl, v); got != 0 {
			t.Fatalf("rangeLimitGet(%d) = %d, want 0", v, got)
		}
	}
	if got := rangeLimitGet(rl, domain.RangeCenter); got != domain.CenterJSample {
		t.Fatalf("rangeLimitGet(RangeCenter) = %d, want %d", got, domain.CenterJSample)
	}
	for _, v := range []int{domain.RangeSubset + domain.MaxJSample, domain.RangeSubset + domain.MaxJSample + 1, 1023, 1024, 1025, 2048, 100000} {
		if got := rangeLimitGet(rl, v); got != 255 {
			t.Fatalf("rangeLimitGet(%d) = %d, want 255", v, got)
		}
	}
	if got := rangeLimitGet64(rl, -1<<40); got != 0 {
		t.Fatalf("rangeLimitGet64(-1<<40) = %d, want 0", got)
	}
	if got := rangeLimitGet64(rl, 1<<40); got != 255 {
		t.Fatalf("rangeLimitGet64(1<<40) = %d, want 255", got)
	}
	if got := rangeLimitFloat(rl, -1e18); got != 0 {
		t.Fatalf("rangeLimitFloat(-1e18) = %d, want 0", got)
	}
	if got := rangeLimitFloat(rl, 1e18); got != 255 {
		t.Fatalf("rangeLimitFloat(1e18) = %d, want 255", got)
	}
}

func TestIFastMultTableRoundsLikeIJG(t *testing.T) {
	var quant [domain.DCTSize2]int32
	for i := range quant {
		quant[i] = 1
	}
	tbl := BuildIFastMultTable(quant)
	const shift = 14 - ifastPass1Bits // 12
	for i := 0; i < domain.DCTSize2; i++ {
		want := (int32(aanscales[i]) + (1 << (shift - 1))) >> shift
		if tbl[i] != want {
			t.Fatalf("IFAST mult[%d] = %d, want %d", i, tbl[i], want)
		}
	}
}

func TestIDCTExtreme16BitQuantClampsWithoutWraparound(t *testing.T) {
	var quant [domain.DCTSize2]int32
	for i := range quant {
		quant[i] = 65535
	}
	rl := NewRangeLimitTable()
	islow := BuildISlowMultTable(quant)
	ifast := BuildIFastMultTable(quant)
	flt := BuildFloatMultTable(quant)

	for _, dc := range []domain.JCOEF{32767, -32768} {
		var coef [domain.DCTSize2]domain.JCOEF
		coef[0] = dc
		coef[1] = dc / 2
		coef[8] = dc / 3
		want := domain.JSAMPLE(255)
		if dc < 0 {
			want = 0
		}

		// ISLOW, IFAST, Float 8x8
		for _, tc := range []struct {
			name string
			fn   func(out []domain.BlockRow)
		}{
			{"islow", func(out []domain.BlockRow) { IDCTISlowImpl(coef[:], islow, out, 0, rl) }},
			{"ifast", func(out []domain.BlockRow) { IDCTIFastImpl(coef[:], ifast, out, 0, rl) }},
			{"float", func(out []domain.BlockRow) { IDCTFloatImpl(coef[:], flt, out, 0, rl) }},
		} {
			out := make([]domain.BlockRow, 8)
			for i := range out {
				out[i] = make(domain.BlockRow, 8)
			}
			tc.fn(out)
			// DC dominates so the center average must not wrap around to the opposite polarity.
			if dc > 0 && out[0][0] == 0 {
				t.Fatalf("%s wrapped positive extreme to 0", tc.name)
			}
			if dc < 0 && out[0][0] == 255 {
				t.Fatalf("%s wrapped negative extreme to 255", tc.name)
			}
		}

		// Pure DC extreme must clamp every pixel uniformly to want across all kernels including 16x16.
		var dcOnly [domain.DCTSize2]domain.JCOEF
		dcOnly[0] = dc
		out16 := make([]domain.BlockRow, 16)
		for i := range out16 {
			out16[i] = make(domain.BlockRow, 16)
		}
		IDCT16x16Impl(dcOnly[:], islow, out16, 0, rl)
		for r := range out16 {
			for c := range out16[r] {
				if out16[r][c] != want {
					t.Fatalf("IDCT16x16 dc=%d at (%d,%d) = %d, want %d", dc, r, c, out16[r][c], want)
				}
			}
		}
		out8 := make([]domain.BlockRow, 8)
		for i := range out8 {
			out8[i] = make(domain.BlockRow, 8)
		}
		IDCTIFastImpl(dcOnly[:], ifast, out8, 0, rl)
		for r := range out8 {
			for c := range out8[r] {
				if out8[r][c] != want {
					t.Fatalf("IDCTIFast dc=%d at (%d,%d) = %d, want %d", dc, r, c, out8[r][c], want)
				}
			}
		}
	}
}

func TestIDCTScaledDownscaleTruncatesHighFrequencies(t *testing.T) {
	var quant [domain.DCTSize2]int32
	for i := range quant {
		quant[i] = 1
	}
	islow := BuildISlowMultTable(quant)
	rl := NewRangeLimitTable()

	for _, dim := range []int{1, 2, 4} {
		var coef [domain.DCTSize2]domain.JCOEF
		// Place strong energy strictly in high AC frequencies >= dim.
		for v := 0; v < domain.DCTSize; v++ {
			for u := 0; u < domain.DCTSize; u++ {
				if v >= dim || u >= dim {
					coef[v*domain.DCTSize+u] = 400
				}
			}
		}
		out := make([]domain.BlockRow, dim)
		for i := range out {
			out[i] = make(domain.BlockRow, dim)
		}
		IDCTScaledISlowImpl(coef[:], islow, out, 0, dim, dim, rl)
		for r := 0; r < dim; r++ {
			for c := 0; c < dim; c++ {
				if out[r][c] != 128 {
					t.Fatalf("dim=%d: high AC frequencies aliased into (%d,%d)=%d, want 128", dim, r, c, out[r][c])
				}
			}
		}
	}
}

func TestIDCTScaledSeparableMatchesDirectReference(t *testing.T) {
	var quant [domain.DCTSize2]int32
	for i := range quant {
		quant[i] = int32(2 + (i % 7))
	}
	islow := BuildISlowMultTable(quant)
	rl := NewRangeLimitTable()
	var coef [domain.DCTSize2]domain.JCOEF
	for i := range coef {
		coef[i] = domain.JCOEF((i*17)%41 - 20)
	}

	const invSqrt2 = 0.7071067811865476
	for _, size := range [][2]int{{1, 1}, {2, 2}, {4, 4}, {4, 8}, {8, 4}, {16, 8}, {8, 16}, {12, 6}} {
		rows, cols := size[0], size[1]
		out := make([]domain.BlockRow, rows)
		for r := range out {
			out[r] = make(domain.BlockRow, cols)
		}
		IDCTScaledISlowImpl(coef[:], islow, out, 0, rows, cols, rl)

		maxV := rows
		if maxV > 8 {
			maxV = 8
		}
		maxU := cols
		if maxU > 8 {
			maxU = 8
		}
		for y := 0; y < rows; y++ {
			for x := 0; x < cols; x++ {
				sum := 0.0
				for v := 0; v < maxV; v++ {
					cv := 1.0
					if v == 0 {
						cv = invSqrt2
					}
					cosY := math.Cos(float64(2*y+1) * float64(v) * math.Pi / float64(2*rows))
					for u := 0; u < maxU; u++ {
						cu := 1.0
						if u == 0 {
							cu = invSqrt2
						}
						cosX := math.Cos(float64(2*x+1) * float64(u) * math.Pi / float64(2*cols))
						dq := float64(coef[v*8+u]) * float64(islow[v*8+u])
						sum += cv * cu * dq * cosY * cosX
					}
				}
				want := rangeLimitFloat(rl, math.Round(sum/4)+float64(domain.RangeCenter))
				if out[y][x] != want {
					t.Fatalf("size=%dx%d at (%d,%d) = %d, want %d", rows, cols, y, x, out[y][x], want)
				}
			}
		}
	}
}
