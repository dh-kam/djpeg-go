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

func TestHardeningRangeLimitFloatNaNAndGuardDefenses(t *testing.T) {
	rl := NewRangeLimitTable()
	if got := rangeLimitFloat(rl, math.NaN()); got != 0 {
		t.Fatalf("rangeLimitFloat(NaN) = %d, want 0", got)
	}
	if got := rangeLimitFloat(rl, math.Inf(-1)); got != 0 {
		t.Fatalf("rangeLimitFloat(-Inf) = %d, want 0", got)
	}
	if got := rangeLimitFloat(rl, math.Inf(1)); got != domain.MaxJSample {
		t.Fatalf("rangeLimitFloat(+Inf) = %d, want %d", got, domain.MaxJSample)
	}

	// NaN/Inf in FloatMultTable must not panic on amd64.
	var nanTbl FloatMultTable
	nanTbl[0] = math.NaN()
	nanTbl[1] = math.Inf(1)
	nanTbl[2] = math.Inf(-1)
	var coef [domain.DCTSize2]domain.JCOEF
	coef[0], coef[1], coef[2] = 1, 1, 1
	out8 := make([]domain.BlockRow, 8)
	for i := range out8 {
		out8[i] = make(domain.BlockRow, 8)
	}
	IDCTFloatImpl(coef[:], &nanTbl, out8, 0, rl)

	// Short/nil inputs across all IDCT implementations and dispatchers must not panic.
	var q [domain.DCTSize2]int32
	islow := BuildISlowMultTable(q)
	ifast := BuildIFastMultTable(q)
	flt := BuildFloatMultTable(q)
	IDCTISlowImpl(nil, islow, out8, 0, rl)
	IDCTISlowImpl(coef[:], nil, out8, 0, rl)
	IDCTISlowImpl(coef[:], islow, out8, -1, rl)
	IDCTISlowImpl(coef[:], islow, out8, 4, rl)
	IDCTIFastImpl(coef[:4], ifast, out8, 0, rl)
	IDCTIFastImpl(coef[:], ifast, out8, 4, rl)
	IDCTFloatImpl(coef[:4], flt, out8, 0, rl)
	IDCTFloatImpl(coef[:], flt, out8, 4, rl)
	IDCT16x16Impl(coef[:], islow, out8, 0, rl)
	IDCTScaledISlowImpl(coef[:], islow, out8, 0, 1000, 1000, rl)

	PerformIDCT(domain.IDCTISlow, coef[:], "wrong-type", out8, 0, rl)
	PerformIDCT(domain.IDCTIFast, coef[:], (*IFASTMultTable)(nil), out8, 0, rl)
	PerformIDCT(domain.IDCTFloat, coef[:], nil, out8, 0, rl)

	var nilDisp *Dispatcher
	nilDisp.Block(0, coef[:], out8, 0, 8, 8)
	disp := NewDispatcher(domain.IDCTISlow, [][domain.DCTSize2]int32{q})
	disp.Block(-1, coef[:], out8, 0, 8, 8)
	disp.Block(5, coef[:], out8, 0, 8, 8)
	disp.Block(0, coef[:], out8, 0, 0, 8)

	// Out-of-16-bit int32 quant value in BuildIFastMultTable must not overflow int32 product
	// and extreme int32 quant values must clamp cleanly without sign inversion.
	var bigQ [domain.DCTSize2]int32
	bigQ[9] = 70000 // 70000 * 31521 = 2,206,470,000 > math.MaxInt32 (before shift)
	bigQ[10] = 400_000_000
	bigQ[11] = -400_000_000
	bigFast := BuildIFastMultTable(bigQ)
	want := int32((int64(70000)*int64(aanscales[9]) + 2048) >> 12)
	if bigFast[9] != want {
		t.Fatalf("BuildIFastMultTable overflow: got %d, want %d", bigFast[9], want)
	}
	if bigFast[10] != math.MaxInt32 {
		t.Fatalf("BuildIFastMultTable +400000000 = %d, want MaxInt32", bigFast[10])
	}
	if bigFast[11] != math.MinInt32 {
		t.Fatalf("BuildIFastMultTable -400000000 = %d, want MinInt32", bigFast[11])
	}

	// [M7] NewRangeLimitTable must return an isolated copy so mutating it
	// cannot corrupt another table or NewDispatcher.
	rl1 := NewRangeLimitTable()
	rl2 := NewRangeLimitTable()
	rl1[domain.RangeCenter] = 0
	if rl2[domain.RangeCenter] != domain.CenterJSample {
		t.Fatalf("NewRangeLimitTable shared mutable singleton: rl2[RangeCenter]=%d", rl2[domain.RangeCenter])
	}
}
