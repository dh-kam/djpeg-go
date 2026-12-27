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

func TestHardeningPrematureMarkerLatchesInsufficientData(t *testing.T) {
	// [H2] Premature 0xFF 0xD0 with AC 1-bit code 0 -> 0x01 must latch
	// insufficientData=true on MCU 0 so subsequent MCUs stay zeroed in O(1).
	dcTbl := &domain.HuffTable{Bits: [17]uint8{0, 1}}
	dcTbl.HuffVal[0] = 0
	dcDerived, err := MakeDerivedHuffTableForClass(dcTbl, true)
	if err != nil {
		t.Fatal(err)
	}
	acTbl := &domain.HuffTable{Bits: [17]uint8{0, 1}}
	acTbl.HuffVal[0] = 0x01 // non-EOB AC symbol
	acDerived, err := MakeDerivedHuffTableForClass(acTbl, false)
	if err != nil {
		t.Fatal(err)
	}

	var state BitReadWorkingState
	InitBitReader(&state, []byte{0xFF, 0xD0})
	var perm BitReadState
	var saved SavableState
	var insufficient bool
	var unread byte

	blocks0 := make([]domain.Block, 1)
	_ = DecodeMCUSequential(&state, &perm, &saved, blocks0, []*DerivedHuffTable{dcDerived}, []*DerivedHuffTable{acDerived}, 1, []int{0}, 0, nil, &insufficient, &unread)
	if !insufficient || unread != 0xD0 {
		t.Fatalf("MCU 0 did not latch insufficientData: insufficient=%v unread=0x%02x", insufficient, unread)
	}
	blocks1 := make([]domain.Block, 1)
	if !DecodeMCUSequential(&state, &perm, &saved, blocks1, []*DerivedHuffTable{dcDerived}, []*DerivedHuffTable{acDerived}, 1, []int{0}, 0, nil, &insufficient, &unread) {
		t.Fatal("MCU 1 returned false")
	}
	for i, v := range blocks1[0] {
		if v != 0 {
			t.Fatalf("MCU 1 coef[%d] = %d, want 0 after insufficientData latched", i, v)
		}
	}

	// [M4] DecodeMCUACFirst must not write past Se when run length r pushes k > Se.
	acRunTbl := &domain.HuffTable{Bits: [17]uint8{0, 1}}
	acRunTbl.HuffVal[0] = 0xF1 // run=15, size=1 -> pushes k=1+15=16 > Se=1
	acRunDerived, err := MakeDerivedHuffTableForClass(acRunTbl, false)
	if err != nil {
		t.Fatal(err)
	}
	var stAC BitReadWorkingState
	InitBitReader(&stAC, []byte{0x7F, 0xFF, 0xD9})
	var permAC BitReadState
	var savedAC SavableState
	var blkAC domain.Block
	insufAC := false
	var unreadAC byte
	_ = DecodeMCUACFirst(&stAC, &permAC, &savedAC, &blkAC, acRunDerived, 1, 1, 0, 0, nil, &insufAC, &unreadAC)
	for i := 2; i < domain.DCTSize2; i++ {
		if blkAC[domain.NaturalOrder[i]] != 0 {
			t.Fatalf("DecodeMCUACFirst wrote out of band at zigzag %d: %d", i, blkAC[domain.NaturalOrder[i]])
		}
	}

	// [M7] Nil pointers, negative BytesInBuffer, zero DerivedHuffTable, bad GetBits/PeekBits.
	var negState BitReadWorkingState
	negState.BytesInBuffer = -5
	var u byte
	if fillBitBuffer(&negState, 1, &u) {
		t.Fatal("negative BytesInBuffer should return false")
	}
	var zeroTbl DerivedHuffTable
	if _, err := HuffDecodeFast(&state, &zeroTbl, &u); err == nil {
		t.Fatal("zero DerivedHuffTable should fail safely without panic")
	}
	InitBitReader(nil, nil)
	if GetBits(nil, 5) != 0 || PeekBits(nil, 5) != 0 || GetBits(&negState, -1) != 0 || GetBits(&negState, 33) != 0 {
		t.Fatal("invalid GetBits/PeekBits should return 0")
	}

	// [M7] ArithDecoder: decodeMCUDCRefine with Ct=-1 and uninitialized A==0 must terminate (no hang).
	var zeroArith ArithDecoder
	var ua byte
	zeroSrc := func() byte { return 0 }
	zeroArith.DecodeMCUProgressive(make([]domain.Block, 1), 1, []int{0}, []ArithComponent{{}}, 0, 0, 1, 0, [domain.NumArithTbls]uint8{}, [domain.NumArithTbls]uint8{}, [domain.NumArithTbls]int{}, zeroSrc, &ua)
	if zeroArith.State.Ct != -1 {
		t.Fatalf("uninitialized ArithDecoder did not trip Ct=-1: got %d", zeroArith.State.Ct)
	}
	zeroArith.InitPass(true, 1, []ArithComponent{{}}, 63, 0, 0, 1, 0)
	if zeroArith.State.FixedBin[0] != 113 {
		t.Fatalf("InitPass FixedBin[0] = %d, want 113", zeroArith.State.FixedBin[0])
	}
	zeroArith.State.Ct = -1
	zeroArith.DecodeMCUProgressive(make([]domain.Block, 1), 1, []int{0}, []ArithComponent{{}}, 0, 0, 1, 0, [domain.NumArithTbls]uint8{}, [domain.NumArithTbls]uint8{}, [domain.NumArithTbls]int{}, zeroSrc, &ua)

	// Round-2: ResetStats on nil receiver and DCContext > DCStatBins-17 must not panic.
	var nilArith *ArithDecoder
	nilArith.ResetStats(1, []ArithComponent{{}}, false, 0, 0, 63)

	var oobArith ArithDecoder
	oobArith.InitPass(false, 1, []ArithComponent{{DCTblNo: 0, ACTblNo: 0}}, 63, 0, 63, 0, 0)
	oobArith.State.DCContext[0] = DCStatBins - 5 // > DCStatBins-17
	oobArith.DecodeMCUSequential(make([]domain.Block, 1), 1, []int{0}, []ArithComponent{{DCTblNo: 0, ACTblNo: 0}}, 0, 63, 63, [domain.NumArithTbls]uint8{}, [domain.NumArithTbls]uint8{}, [domain.NumArithTbls]int{}, zeroSrc, &ua)
	if oobArith.State.Ct != -1 {
		t.Fatalf("OOB DCContext did not trip Ct=-1: got %d", oobArith.State.Ct)
	}
}
