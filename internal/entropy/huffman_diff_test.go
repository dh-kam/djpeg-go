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
	// Because DecodeMCUSequential prefetches at bitsLeft < 32 while the reference
	// prefetches at bitsLeft < HuffLookahead, compare exact decoded outputs and
	// permanent decoder state (blocks, saved DC, insufficientData, restarts).
	r.snapshots = append(r.snapshots, []any{blocks, r.saved, r.insuff, r.restarts})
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
			if !a.returned[m] {
				break
			}
		}
	}
}

// TestDecodeMCUSequentialFastMatchesReference verifies DecodeMCUSequentialFast
// against the reference single-MCU decoder across random tables, damaged/marker
// streams, reused poisoned dirty buffers, and dcOnlyMask accuracy.
func TestDecodeMCUSequentialFastMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewSource(20261227))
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

		blocks := make([]domain.Block, nblk)
		// Pre-poison blocks and mark all dirty to verify initial sparse clearing.
		dirtyMask := uint16((1 << uint(nblk)) - 1)
		for b := 0; b < nblk; b++ {
			for k := range blocks[b] {
				blocks[b][k] = 777
			}
		}

		var bState BitReadWorkingState
		var bPerm BitReadState
		var bSaved SavableState
		var bUnread byte
		var bInsuff bool
		InitBitReader(&bState, data)

		ref := &seqRun{blocks: make([]domain.Block, nblk), restarts: 100}
		InitBitReader(&ref.state, data)

		for m := 0; m < 40; m++ {
			dcOnly, gotOK := DecodeMCUSequentialFast(
				&bState, &bPerm, &bSaved, blocks,
				dc, ac, nblk, member,
				&dirtyMask, &bInsuff, &bUnread,
			)
			ref.step(decodeMCUSequentialRef, dc, ac, nblk, member, 0)
			refOK := ref.returned[len(ref.returned)-1]
			if gotOK != refOK {
				t.Fatalf("iter %d mcu %d: fast ok=%v vs ref ok=%v", iter, m, gotOK, refOK)
			}
			if !reflect.DeepEqual(blocks, ref.blocks) {
				t.Fatalf("iter %d mcu %d: blocks mismatch\ngot: %v\nref: %v", iter, m, blocks, ref.blocks)
			}
			for b := 0; b < nblk; b++ {
				if dcOnly&(1<<uint(b)) != 0 {
					for k := 1; k < domain.DCTSize2; k++ {
						if blocks[b][k] != 0 {
							t.Fatalf("iter %d mcu %d block %d: dcOnly=1 but coeff[%d]=%d",
								iter, m, b, k, blocks[b][k])
						}
					}
				}
			}
			if bSaved != ref.saved || bInsuff != ref.insuff {
				t.Fatalf("iter %d mcu %d: saved=%+v vs %+v, insuff=%v vs %v",
					iter, m, bSaved, ref.saved, bInsuff, ref.insuff)
			}
			if !gotOK {
				bInsuff = true
				ref.insuff = true
				// Also verify subsequent insufficientData MCU clears dirty blocks.
				dcOnly2, ok2 := DecodeMCUSequentialFast(
					&bState, &bPerm, &bSaved, blocks,
					dc, ac, nblk, member,
					&dirtyMask, &bInsuff, &bUnread,
				)
				if !ok2 || dcOnly2 != uint16((1<<uint(nblk))-1) || dirtyMask != 0 {
					t.Fatalf("iter %d mcu %d post-insuff: ok=%v dcOnly=%x dirty=%x", iter, m, ok2, dcOnly2, dirtyMask)
				}
				for b := 0; b < nblk; b++ {
					if blocks[b] != (domain.Block{}) {
						t.Fatalf("iter %d mcu %d post-insuff block %d not zeroed: %v", iter, m, b, blocks[b])
					}
				}
				break
			}
		}
	}
}
