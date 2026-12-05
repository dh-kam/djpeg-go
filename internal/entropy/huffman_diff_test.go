package entropy

import (
	"math/rand"
	"reflect"
	"testing"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

// randomHuffTable returns a random but legal Huffman table whose symbols are
// drawn from [0,maxSym].
func randomHuffTable(rng *rand.Rand, maxSym int) *DerivedHuffTable {
	for {
		h := &domain.HuffTable{}
		n := 0
		maxLen := 2 + rng.Intn(15)
		for l := 1; l <= maxLen; l++ {
			c := 0
			if rng.Intn(3) != 0 {
				c = rng.Intn(1 << uint(min(l, 4)))
			}
			if n+c > maxSym+1 {
				c = maxSym + 1 - n
			}
			h.Bits[l] = uint8(c)
			n += c
		}
		if n == 0 {
			continue
		}
		perm := rng.Perm(maxSym + 1)
		for i := 0; i < n; i++ {
			h.HuffVal[i] = uint8(perm[i])
		}
		if d, err := MakeDerivedHuffTable(h); err == nil {
			return d
		}
	}
}

func randomScanData(rng *rand.Rand) []byte {
	n := rng.Intn(400)
	data := make([]byte, 0, n+4)
	for len(data) < n {
		switch rng.Intn(40) {
		case 0:
			data = append(data, 0xFF, 0x00)
		case 1:
			if rng.Intn(6) == 0 { // marker: stops the entropy-coded segment
				data = append(data, 0xFF, byte(0xD0+rng.Intn(10)))
			}
		case 2:
			data = append(data, 0xFF, 0xFF, 0x00)
		default:
			data = append(data, byte(rng.Intn(256)))
		}
	}
	return data
}

type seqRun struct {
	state     BitReadWorkingState
	perm      BitReadState
	saved     SavableState
	unread    byte
	insuff    bool
	restarts  int
	blocks    []domain.Block
	returned  []bool
	snapshots []any
}

func (r *seqRun) step(fn func(*BitReadWorkingState, *BitReadState, *SavableState, []domain.Block, []*DerivedHuffTable, []*DerivedHuffTable, int, []int, int, *int, *bool, *byte) bool,
	dc, ac []*DerivedHuffTable, nblk int, member []int, restartInterval int) {
	for i := range r.blocks {
		r.blocks[i] = domain.Block{}
	}
	ok := fn(&r.state, &r.perm, &r.saved, r.blocks, dc, ac, nblk, member, restartInterval, &r.restarts, &r.insuff, &r.unread)
	r.returned = append(r.returned, ok)
	blocks := append([]domain.Block(nil), r.blocks...)
	r.snapshots = append(r.snapshots, []any{blocks, r.state.GetBuffer, r.state.BitsLeft, len(r.state.NextInputByte), r.state.BytesInBuffer,
		r.perm, r.saved, r.unread, r.insuff, r.restarts})
}

// TestDecodeMCUSequentialMatchesReference compares the optimized decoder with
// the straightforward port on random tables and random (often damaged,
// marker-laden) data, including every piece of state it mutates.
func TestDecodeMCUSequentialMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewSource(20260205))
	for iter := 0; iter < 3000; iter++ {
		nblk := 1 + rng.Intn(6)
		dc := make([]*DerivedHuffTable, nblk)
		ac := make([]*DerivedHuffTable, nblk)
		member := make([]int, nblk)
		dcT := []*DerivedHuffTable{randomHuffTable(rng, 11), randomHuffTable(rng, 11)}
		acT := []*DerivedHuffTable{randomHuffTable(rng, 255), randomHuffTable(rng, 255)}
		for i := range dc {
			member[i] = rng.Intn(3)
			dc[i] = dcT[member[i]&1]
			ac[i] = acT[member[i]&1]
		}
		data := randomScanData(rng)
		restartInterval := rng.Intn(2) * 3

		mk := func() *seqRun {
			r := &seqRun{blocks: make([]domain.Block, nblk), restarts: 100}
			InitBitReader(&r.state, data)
			return r
		}
		a, b := mk(), mk()
		for m := 0; m < 40; m++ {
			func() {
				defer func() {
					if r := recover(); r != nil {
						for i := range dc {
							t.Logf("dc%d bits=%v", i, dc[i].Pub.Bits)
							t.Logf("ac%d bits=%v max=%v off=%v", i, ac[i].Pub.Bits, ac[i].MaxCode, ac[i].ValOffset)
						}
						panic(r)
					}
				}()
				a.step(DecodeMCUSequential, dc, ac, nblk, member, restartInterval)
			}()
			b.step(decodeMCUSequentialRef, dc, ac, nblk, member, restartInterval)
			if a.returned[m] != b.returned[m] || !reflect.DeepEqual(a.snapshots[m], b.snapshots[m]) {
				t.Fatalf("iter %d mcu %d: optimized decoder diverged from reference\nret %v vs %v\n%+v\n%+v",
					iter, m, a.returned[m], b.returned[m], a.snapshots[m], b.snapshots[m])
			}
		}
	}
}
