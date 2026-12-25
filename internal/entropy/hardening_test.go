package entropy

import (
	"errors"
	"testing"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

func TestHardeningMakeDerivedHuffTable(t *testing.T) {
	if _, err := MakeDerivedHuffTable(nil); !errors.Is(err, ErrBadHuffTable) {
		t.Fatalf("nil table err = %v, want ErrBadHuffTable", err)
	}
	dcTbl := &domain.HuffTable{
		Bits: [17]uint8{0, 1},
	}
	dcTbl.HuffVal[0] = 20 // invalid DC symbol (> 15)
	if _, err := MakeDerivedHuffTableForClass(dcTbl, true); !errors.Is(err, ErrBadHuffTable) {
		t.Fatalf("DC symbol 20 err = %v, want ErrBadHuffTable", err)
	}
	// AC table may validly hold symbol 20 (run=1, size=4).
	if _, err := MakeDerivedHuffTableForClass(dcTbl, false); err != nil {
		t.Fatalf("AC symbol 20 unexpected err = %v", err)
	}
}

func TestHardeningFillBitBufferPrematureEOFNoNegativeBitsLeft(t *testing.T) {
	// DC table mapping 1-bit code 0 -> symbol 11 (needs 11 extra bits).
	dcTbl := &domain.HuffTable{Bits: [17]uint8{0, 1}}
	dcTbl.HuffVal[0] = 11
	dcDerived, err := MakeDerivedHuffTableForClass(dcTbl, true)
	if err != nil {
		t.Fatal(err)
	}
	acTbl := &domain.HuffTable{Bits: [17]uint8{0, 1}}
	acTbl.HuffVal[0] = 0
	acDerived, err := MakeDerivedHuffTable(acTbl)
	if err != nil {
		t.Fatal(err)
	}

	// Only 1 byte available: 1 bit consumed by DC symbol 11, leaving 7 bits < 11 and no marker.
	var state BitReadWorkingState
	InitBitReader(&state, []byte{0x00})
	var perm BitReadState
	var saved SavableState
	blocks := make([]domain.Block, 1)
	insufficient := false
	var unread byte

	ok := DecodeMCUSequential(
		&state, &perm, &saved, blocks,
		[]*DerivedHuffTable{dcDerived}, []*DerivedHuffTable{acDerived},
		1, []int{0}, 0, nil, &insufficient, &unread,
	)
	if ok {
		t.Fatal("DecodeMCUSequential should return false on truncated extra bits")
	}
	if state.BitsLeft < 0 || perm.BitsLeft < 0 {
		t.Fatalf("negative BitsLeft: state=%d perm=%d", state.BitsLeft, perm.BitsLeft)
	}
}

func TestHardeningProgressiveHuffmanOutOfRangeParams(t *testing.T) {
	acTbl := &domain.HuffTable{Bits: [17]uint8{0, 1}}
	acTbl.HuffVal[0] = 0x11
	acDerived, err := MakeDerivedHuffTable(acTbl)
	if err != nil {
		t.Fatal(err)
	}

	var state BitReadWorkingState
	InitBitReader(&state, []byte{0x00, 0x00, 0x00, 0x00})
	var perm BitReadState
	var saved SavableState
	var block domain.Block
	insufficient := false
	var unread byte

	for _, tc := range []struct {
		name       string
		ss, se, al int
	}{
		{"Se_too_large", 1, 200, 0},
		{"Ss_too_large", 100, 120, 0},
		{"Ss_zero", 0, 63, 0},
		{"Ss_gt_Se", 10, 5, 0},
		{"Al_too_large", 1, 63, 15},
	} {
		t.Run("ACFirst/"+tc.name, func(t *testing.T) {
			if DecodeMCUACFirst(&state, &perm, &saved, &block, acDerived, tc.ss, tc.se, tc.al, 0, nil, &insufficient, &unread) {
				t.Fatalf("expected false for %+v", tc)
			}
		})
		t.Run("ACRefine/"+tc.name, func(t *testing.T) {
			if DecodeMCUACRefine(&state, &perm, &saved, &block, acDerived, tc.ss, tc.se, tc.al, 0, nil, &insufficient, &unread) {
				t.Fatalf("expected false for %+v", tc)
			}
		})
	}
}

func TestHardeningArithmeticOutOfRangeParamsAndTrailingFF(t *testing.T) {
	ad := NewArithDecoder()
	comps := []ArithComponent{{DCTblNo: 0, ACTblNo: 0}}
	ad.InitPass(true, 1, comps, 63, 1, 63, 0, 0)
	blocks := make([]domain.Block, 1)
	var dcL, dcU [domain.NumArithTbls]uint8
	var acK [domain.NumArithTbls]int
	var unread byte
	alwaysFF := func() byte { return 0xFF }

	// Out-of-range Ss/Se/Al must not panic.
	ad.DecodeMCUProgressive(blocks, 1, []int{0}, comps, 90, 200, 0, 0, dcL, dcU, acK, func() byte { return 0 }, &unread)
	ad.State.Ct = -16
	ad.DecodeMCUProgressive(blocks, 1, []int{0}, comps, 90, 200, 1, 0, dcL, dcU, acK, func() byte { return 0 }, &unread)
	ad.State.Ct = -16
	ad.DecodeMCUProgressive(blocks, 1, []int{0}, comps, 1, 63, 0, 15, dcL, dcU, acK, func() byte { return 0 }, &unread)

	// Pathological always-0xFF source must terminate instead of looping forever.
	ad2 := NewArithDecoder()
	ad2.InitPass(true, 1, comps, 63, 1, 63, 0, 0)
	unread = 0
	ad2.DecodeMCUProgressive(blocks, 1, []int{0}, comps, 1, 5, 0, 0, dcL, dcU, acK, alwaysFF, &unread)
	if unread == 0 {
		t.Fatal("expected always-0xFF source to trip unreadMarker")
	}
}

func TestHardeningHuffmanSWARInconsistentStateNoPanic(t *testing.T) {
	dcTbl := &domain.HuffTable{}
	dcTbl.Bits[1] = 1
	dcTbl.HuffVal[0] = 0
	dcDerived, err := MakeDerivedHuffTable(dcTbl)
	if err != nil {
		t.Fatal(err)
	}
	acTbl := &domain.HuffTable{}
	acTbl.Bits[1] = 1
	acTbl.HuffVal[0] = 0
	acDerived, err := MakeDerivedHuffTable(acTbl)
	if err != nil {
		t.Fatal(err)
	}

	// BytesInBuffer larger than len(NextInputByte) and negative BitsLeft must not panic.
	state := BitReadWorkingState{
		NextInputByte: []byte{0x00, 0x00},
		BytesInBuffer: 100,
	}
	perm := BitReadState{BitsLeft: -5}
	var saved SavableState
	blocks := make([]domain.Block, 1)
	var insufficient bool
	var unread byte
	_ = DecodeMCUSequential(
		&state, &perm, &saved,
		blocks,
		[]*DerivedHuffTable{dcDerived},
		[]*DerivedHuffTable{acDerived},
		1,
		[]int{0},
		0, nil, &insufficient, &unread,
	)
}
