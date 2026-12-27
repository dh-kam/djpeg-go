package idct

import (
	"testing"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

func flatQuant() [domain.DCTSize2]int32 {
	var q [domain.DCTSize2]int32
	for i := range q {
		q[i] = 8
	}
	return q
}

func rows(n, width int) []domain.BlockRow {
	out := make([]domain.BlockRow, n)
	for i := range out {
		out[i] = make(domain.BlockRow, width)
	}
	return out
}

func testBlock() []domain.JCOEF {
	b := make([]domain.JCOEF, domain.DCTSize2)
	b[0] = 40
	b[1] = -9
	b[8] = 6
	b[9] = 3
	return b
}

func TestDispatcherEightByEightMethodsAgreeClosely(t *testing.T) {
	quant := [][domain.DCTSize2]int32{flatQuant()}
	var results [3][]domain.BlockRow
	for i, m := range []domain.IDCTMethod{domain.IDCTISlow, domain.IDCTIFast, domain.IDCTFloat} {
		out := rows(8, 8)
		NewDispatcher(m, quant).Block(0, testBlock(), out, 0, 8, 8)
		results[i] = out
	}
	for r := 0; r < 8; r++ {
		for c := 0; c < 8; c++ {
			for _, k := range []int{1, 2} {
				d := int(results[0][r][c]) - int(results[k][r][c])
				if d < -3 || d > 3 {
					t.Fatalf("method %d differs from ISLOW at (%d,%d): %d vs %d", k, r, c, results[k][r][c], results[0][r][c])
				}
			}
		}
	}
	// A positive DC term must brighten the block above mid gray.
	if results[0][4][4] <= 128 {
		t.Fatalf("DC 40*8 should lift mid gray, got %d", results[0][4][4])
	}
}

func TestDispatcherScaledBlocksIgnoreRequestedMethod(t *testing.T) {
	quant := [][domain.DCTSize2]int32{flatQuant()}
	var base [][]domain.BlockRow
	for _, m := range []domain.IDCTMethod{domain.IDCTISlow, domain.IDCTIFast, domain.IDCTFloat} {
		for _, size := range []int{16, 4} {
			out := rows(size, size)
			NewDispatcher(m, quant).Block(0, testBlock(), out, 0, size, size)
			base = append(base, out)
		}
	}
	for size := 0; size < 2; size++ {
		for m := 1; m < 3; m++ {
			a, b := base[size], base[m*2+size]
			for r := range a {
				for c := range a[r] {
					if a[r][c] != b[r][c] {
						t.Fatalf("scaled size index %d: method %d differs at (%d,%d)", size, m, r, c)
					}
				}
			}
		}
	}
}

func TestDispatcherWritesAtColumnOffset(t *testing.T) {
	quant := [][domain.DCTSize2]int32{flatQuant()}
	out := rows(8, 16)
	NewDispatcher(domain.IDCTISlow, quant).Block(0, testBlock(), out, 8, 8, 8)
	for r := 0; r < 8; r++ {
		for c := 0; c < 8; c++ {
			if out[r][c] != 0 {
				t.Fatalf("wrote outside the block at (%d,%d)", r, c)
			}
		}
	}
	if out[0][8] == 0 && out[7][15] == 0 {
		t.Fatal("nothing written at the requested column")
	}
}

func TestDispatcherBlockFlatMatchesBlock(t *testing.T) {
	quants := [][domain.DCTSize2]int32{
		flatQuant(),
		func() [domain.DCTSize2]int32 {
			var q [domain.DCTSize2]int32
			for i := range q {
				q[i] = 65535
			}
			return q
		}(),
	}
	dcOnlyBlock := make([]domain.JCOEF, domain.DCTSize2)
	dcOnlyBlock[0] = -123

	for qi, q := range quants {
		for _, m := range []domain.IDCTMethod{domain.IDCTISlow, domain.IDCTIFast, domain.IDCTFloat} {
			d := NewDispatcher(m, [][domain.DCTSize2]int32{q})
			for _, dims := range [][2]int{{8, 8}, {16, 16}, {4, 4}} {
				rH, rW := dims[0], dims[1]
				stride := rW + 7
				for _, tc := range []struct {
					name   string
					coef   []domain.JCOEF
					dcOnly bool
				}{
					{"full", testBlock(), false},
					{"dcOnly", dcOnlyBlock, true},
					{"dcFull", dcOnlyBlock, false},
				} {
					ref := rows(rH, stride)
					d.Block(0, tc.coef, ref, 3, rH, rW)

					flat := make([]byte, rH*stride)
					d.BlockFlat(0, tc.coef, flat[3:], stride, rH, rW, tc.dcOnly)

					for r := 0; r < rH; r++ {
						for c := 0; c < rW; c++ {
							got := flat[r*stride+3+c]
							want := ref[r][3+c]
							if got != want {
								t.Fatalf("q=%d method=%d %dx%d %s at (%d,%d): got %d want %d",
									qi, m, rH, rW, tc.name, r, c, got, want)
							}
						}
					}
				}
			}
		}
	}
}
