package entropy

import (
	"github.com/dh-kam/djpeg-go/internal/domain"
	"testing"
)

func TestMakeDerivedHuffTable(t *testing.T) {
	// Standard DC luminance table
	htbl := &domain.HuffTable{
		Bits: [17]uint8{0, 0, 1, 5, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0, 0, 0},
	}
	for i, v := range []uint8{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11} {
		htbl.HuffVal[i] = v
	}

	dtbl, err := MakeDerivedHuffTable(htbl)
	if err != nil {
		t.Fatalf("MakeDerivedHuffTable error: %v", err)
	}
	if dtbl == nil {
		t.Fatal("MakeDerivedHuffTable returned nil")
	}
	if dtbl.Pub == nil || dtbl.Pub.Bits != htbl.Bits || dtbl.Pub.HuffVal != htbl.HuffVal {
		t.Error("Pub should match original table contents")
	}

	// Verify MaxCode entries are set
	hasCode := false
	for l := 1; l <= 16; l++ {
		if dtbl.MaxCode[l] >= 0 {
			hasCode = true
		}
	}
	if !hasCode {
		t.Error("expected at least one non-negative MaxCode entry")
	}

	// Verify sentinel
	if dtbl.MaxCode[17] != 0xFFFFF {
		t.Errorf("MaxCode[17] = %d, want 0xFFFFF", dtbl.MaxCode[17])
	}

	// Verify lookahead table has entries
	nonZero := 0
	for i := 0; i < 1<<HuffLookahead; i++ {
		if dtbl.LookaheadNBits(i) != 0 {
			nonZero++
		}
	}
	if nonZero == 0 {
		t.Error("expected non-zero entries in lookahead table")
	}
}

func TestMakeDerivedHuffTableSimple(t *testing.T) {
	// Simple table: 1 code of length 1, symbol = 42
	htbl := &domain.HuffTable{
		Bits: [17]uint8{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}
	htbl.HuffVal[0] = 42

	dtbl, err := MakeDerivedHuffTable(htbl)
	if err != nil {
		t.Fatalf("MakeDerivedHuffTable error: %v", err)
	}

	// Code 0 (1 bit) should map to symbol 42 for all prefixes whose top bit is 0.
	for look := 0; look < 1<<(HuffLookahead-1); look++ {
		if dtbl.LookaheadSym(look) != 42 || dtbl.LookaheadNBits(look) != 1 {
			t.Errorf("LookaheadSym[%d]=%d, LookaheadNBits[%d]=%d; want 42, 1",
				look, dtbl.LookaheadSym(look), look, dtbl.LookaheadNBits(look))
		}
	}
}

func TestMakeDerivedHuffTableInvalid(t *testing.T) {
	tests := []struct {
		name string
		tbl  *domain.HuffTable
	}{
		{
			name: "too many symbols",
			tbl: func() *domain.HuffTable {
				t := &domain.HuffTable{}
				// Set bits to total > 256
				for i := 1; i <= 16; i++ {
					t.Bits[i] = 17
				}
				return t
			}(),
		},
		{
			name: "overflow code at length",
			tbl: func() *domain.HuffTable {
				t := &domain.HuffTable{}
				// 2 codes of length 1 => codes 0 and 1
				// Then 1 code of length 2 => code 10, but after shift code space = 100 = 4
				// which is >= 4 = 1 << 2, so should fail
				t.Bits[1] = 2
				t.Bits[2] = 1
				t.HuffVal[0] = 0
				t.HuffVal[1] = 1
				t.HuffVal[2] = 2
				return t
			}(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := MakeDerivedHuffTable(tt.tbl)
			if err == nil {
				t.Error("expected error for invalid table")
			}
			if err != ErrBadHuffTable {
				t.Errorf("error = %v, want ErrBadHuffTable", err)
			}
		})
	}
}

func TestHuffExtend(t *testing.T) {
	tests := []struct {
		x, s int
		want int
	}{
		// s=1: bmask[0]=0, bmask[1]=1. x<=0 means x-1. x=0 => -1, x=1 => 1
		{0, 1, -1},
		{1, 1, 1},
		// s=2: bmask[1]=1, bmask[2]=3. x<=1 means x-3.
		{0, 2, -3},
		{1, 2, -2},
		{2, 2, 2},
		{3, 2, 3},
		// s=3: bmask[2]=3, bmask[3]=7. x<=3 means x-7.
		{0, 3, -7},
		{3, 3, -4},
		{4, 3, 4},
		{7, 3, 7},
		// s=8:
		{0, 8, -255},
		{127, 8, -128},
		{128, 8, 128},
		{255, 8, 255},
		// s=11 (DC coefficient max category):
		{0, 11, -2047},
		{1023, 11, -1024},
		{1024, 11, 1024},
		{2047, 11, 2047},
	}
	for _, tt := range tests {
		got := HuffExtend(tt.x, tt.s)
		if got != tt.want {
			t.Errorf("HuffExtend(%d, %d) = %d, want %d", tt.x, tt.s, got, tt.want)
		}
	}
}

func TestHuffExtendNegativeValue(t *testing.T) {
	// Additional tests: s=4, bmask[3]=7, bmask[4]=15
	// Values 0..7 are negative (add -15), values 8..15 are positive
	for x := 0; x <= 7; x++ {
		got := HuffExtend(x, 4)
		want := x - 15
		if got != want {
			t.Errorf("HuffExtend(%d, 4) = %d, want %d", x, got, want)
		}
	}
	for x := 8; x <= 15; x++ {
		got := HuffExtend(x, 4)
		if got != x {
			t.Errorf("HuffExtend(%d, 4) = %d, want %d", x, got, x)
		}
	}
}

func TestInitBitReader(t *testing.T) {
	var state BitReadWorkingState
	data := []byte{0xFF, 0x00, 0x12, 0x34}
	InitBitReader(&state, data)

	if state.BytesInBuffer != len(data) {
		t.Errorf("BytesInBuffer = %d, want %d", state.BytesInBuffer, len(data))
	}
	if state.GetBuffer != 0 {
		t.Errorf("GetBuffer = %d, want 0", state.GetBuffer)
	}
	if state.BitsLeft != 0 {
		t.Errorf("BitsLeft = %d, want 0", state.BitsLeft)
	}
}

func makeSimpleDHT() *DerivedHuffTable {
	// Build a simple Huffman table:
	// 2 codes of length 2: code 00 -> symbol 0, code 01 -> symbol 1
	htbl := &domain.HuffTable{
		Bits: [17]uint8{0, 0, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}
	htbl.HuffVal[0] = 0
	htbl.HuffVal[1] = 1

	dtbl, err := MakeDerivedHuffTable(htbl)
	if err != nil {
		panic(err)
	}
	return dtbl
}

func TestHuffDecodeFast(t *testing.T) {
	dtbl := makeSimpleDHT()
	// Table: 2 codes of length 2
	// code 00 (2 bits) -> symbol 0
	// code 01 (2 bits) -> symbol 1

	// Bit stream: 00 01 00 = 0001_00xx
	// Left-justified in bytes: 0001_0000 = 0x10, pad zeros
	data := []byte{0x10, 0x00, 0x00, 0x00}

	var state BitReadWorkingState
	InitBitReader(&state, data)
	var unreadMarker byte

	// Decode symbol 0: bits = 00 -> symbol 0
	sym, err := HuffDecodeFast(&state, dtbl, &unreadMarker)
	if err != nil {
		t.Fatalf("HuffDecodeFast error: %v", err)
	}
	if sym != 0 {
		t.Errorf("first symbol = %d, want 0", sym)
	}

	// Decode symbol 1: bits = 01 -> symbol 1
	sym, err = HuffDecodeFast(&state, dtbl, &unreadMarker)
	if err != nil {
		t.Fatalf("HuffDecodeFast error: %v", err)
	}
	if sym != 1 {
		t.Errorf("second symbol = %d, want 1", sym)
	}

	// Decode symbol 0 again: bits = 00 -> symbol 0
	sym, err = HuffDecodeFast(&state, dtbl, &unreadMarker)
	if err != nil {
		t.Fatalf("HuffDecodeFast error: %v", err)
	}
	if sym != 0 {
		t.Errorf("third symbol = %d, want 0", sym)
	}
}

func TestDecodeMCUSequentialBasic(t *testing.T) {
	// Create a simple DC-only Huffman table: 1 code of length 2, symbol 0 (category 0 = value 0)
	dcTbl := &domain.HuffTable{
		Bits: [17]uint8{0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}
	dcTbl.HuffVal[0] = 0 // category 0 = DC coefficient is 0

	dcDerived, err := MakeDerivedHuffTable(dcTbl)
	if err != nil {
		t.Fatalf("MakeDerivedHuffTable DC: %v", err)
	}

	// AC table: EOB (0x00) code
	acTbl := &domain.HuffTable{
		Bits: [17]uint8{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}
	acTbl.HuffVal[0] = 0x00 // EOB

	acDerived, err := MakeDerivedHuffTable(acTbl)
	if err != nil {
		t.Fatalf("MakeDerivedHuffTable AC: %v", err)
	}

	// Compressed data: DC code "00" (2 bits) + AC EOB code "0" (1 bit) = 000xxxxx
	// Byte: 0000_0000 = 0x00
	data := []byte{0x00, 0x00, 0x00, 0x00}

	var state BitReadWorkingState
	InitBitReader(&state, data)

	// Pre-load the bit buffer manually by calling fillBitBuffer
	var unreadMarker byte
	fillBitBuffer(&state, 0, &unreadMarker)

	permState := BitReadState{
		GetBuffer: state.GetBuffer,
		BitsLeft:  state.BitsLeft,
	}

	savedState := SavableState{}
	blocks := make([]domain.Block, 1)
	mcuMembership := []int{0}
	insufficientData := false
	restartsToGo := 1

	ok := DecodeMCUSequential(
		&state,
		&permState,
		&savedState,
		blocks,
		[]*DerivedHuffTable{dcDerived},
		[]*DerivedHuffTable{acDerived},
		1, // blocksInMCU
		mcuMembership,
		0, // restartInterval
		&restartsToGo,
		&insufficientData,
		&unreadMarker,
	)

	if !ok {
		t.Fatal("DecodeMCUSequential returned false")
	}

	// With DC category 0, DC value should be 0
	if blocks[0][0] != 0 {
		t.Errorf("block[0] = %d, want 0", blocks[0][0])
	}

	// All AC coefficients should be 0 (from EOB)
	for k := 1; k < domain.DCTSize2; k++ {
		if blocks[0][k] != 0 {
			t.Errorf("block[%d] = %d, want 0 (AC should be zero from EOB)", k, blocks[0][k])
		}
	}
}

func TestDecodeMCUSequentialWithDCValue(t *testing.T) {
	// DC table: category 2 (value in -3..3 range) -> code length 2
	// AC table: EOB
	dcTbl := &domain.HuffTable{
		Bits: [17]uint8{0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}
	dcTbl.HuffVal[0] = 2 // category 2: 2 additional bits

	dcDerived, err := MakeDerivedHuffTable(dcTbl)
	if err != nil {
		t.Fatalf("MakeDerivedHuffTable DC: %v", err)
	}

	acTbl := &domain.HuffTable{
		Bits: [17]uint8{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}
	acTbl.HuffVal[0] = 0x00 // EOB

	acDerived, err := MakeDerivedHuffTable(acTbl)
	if err != nil {
		t.Fatalf("MakeDerivedHuffTable AC: %v", err)
	}

	// DC code "00" (2 bits) -> category 2
	// Additional bits: "11" (2 bits) -> value 3 (since HuffExtend(3,2)=3)
	// AC EOB code "0" (1 bit)
	// Bitstream: 00 11 0 = 00110_xxx
	// Byte: 0011_0000 = 0x30
	data := []byte{0x30, 0x00, 0x00, 0x00}

	var state BitReadWorkingState
	InitBitReader(&state, data)

	var unreadMarker byte
	fillBitBuffer(&state, 0, &unreadMarker)

	permState := BitReadState{
		GetBuffer: state.GetBuffer,
		BitsLeft:  state.BitsLeft,
	}

	savedState := SavableState{}
	blocks := make([]domain.Block, 1)
	mcuMembership := []int{0}
	insufficientData := false
	restartsToGo := 1

	ok := DecodeMCUSequential(
		&state,
		&permState,
		&savedState,
		blocks,
		[]*DerivedHuffTable{dcDerived},
		[]*DerivedHuffTable{acDerived},
		1,
		mcuMembership,
		0,
		&restartsToGo,
		&insufficientData,
		&unreadMarker,
	)

	if !ok {
		t.Fatal("DecodeMCUSequential returned false")
	}

	// DC value should be 3
	if blocks[0][0] != 3 {
		t.Errorf("block[0] = %d, want 3", blocks[0][0])
	}
}

func TestDecodeMCUSequentialRestartInterval(t *testing.T) {
	dcTbl := &domain.HuffTable{
		Bits: [17]uint8{0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}
	dcTbl.HuffVal[0] = 0

	acTbl := &domain.HuffTable{
		Bits: [17]uint8{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}
	acTbl.HuffVal[0] = 0x00

	dcDerived, _ := MakeDerivedHuffTable(dcTbl)
	acDerived, _ := MakeDerivedHuffTable(acTbl)

	var state BitReadWorkingState
	var permState BitReadState
	savedState := SavableState{}
	blocks := make([]domain.Block, 1)
	mcuMembership := []int{0}
	insufficientData := false
	var unreadMarker byte

	// Test that restartsToGo=0 returns false
	restartsToGo := 0
	ok := DecodeMCUSequential(
		&state, &permState, &savedState, blocks,
		[]*DerivedHuffTable{dcDerived}, []*DerivedHuffTable{acDerived},
		1, mcuMembership,
		10, // restartInterval > 0
		&restartsToGo, &insufficientData, &unreadMarker,
	)
	if ok {
		t.Error("expected false when restartsToGo=0")
	}
}

func TestDecodeMCUDCFirst(t *testing.T) {
	// DC table: 1 code of length 1, symbol 0 (category 0 = value 0)
	dcTbl := &domain.HuffTable{
		Bits: [17]uint8{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}
	dcTbl.HuffVal[0] = 0

	dcDerived, err := MakeDerivedHuffTable(dcTbl)
	if err != nil {
		t.Fatalf("MakeDerivedHuffTable: %v", err)
	}

	data := []byte{0x00, 0x00, 0x00, 0x00}
	var state BitReadWorkingState
	InitBitReader(&state, data)
	var unreadMarker byte
	fillBitBuffer(&state, 0, &unreadMarker)

	permState := BitReadState{
		GetBuffer: state.GetBuffer,
		BitsLeft:  state.BitsLeft,
	}

	savedState := SavableState{}
	blocks := make([]domain.Block, 1)
	mcuMembership := []int{0}
	insufficientData := false
	restartsToGo := 1

	ok := DecodeMCUDCFirst(
		&state, &permState, &savedState, blocks,
		[]*DerivedHuffTable{dcDerived},
		1, mcuMembership,
		0, // Al = 0
		0, // restartInterval
		&restartsToGo, &insufficientData, &unreadMarker,
	)
	if !ok {
		t.Fatal("DecodeMCUDCFirst returned false")
	}
	// DC category 0, value 0, with Al=0
	if blocks[0][0] != 0 {
		t.Errorf("block[0] = %d, want 0", blocks[0][0])
	}
}

func TestDecodeMCUDCRefine(t *testing.T) {
	data := []byte{0x00, 0x00, 0x00, 0x00}
	var state BitReadWorkingState
	InitBitReader(&state, data)
	var unreadMarker byte
	fillBitBuffer(&state, 0, &unreadMarker)

	permState := BitReadState{
		GetBuffer: state.GetBuffer,
		BitsLeft:  state.BitsLeft,
	}

	blocks := make([]domain.Block, 1)
	blocks[0][0] = 10 // initial DC value
	restartsToGo := 1

	ok := DecodeMCUDCRefine(
		&state, &permState, blocks,
		1, // blocksInMCU
		1, // Al = 1 (refine by adding bit 1 or 0 to position 1)
		0, // restartInterval
		&restartsToGo, &unreadMarker,
	)
	if !ok {
		t.Fatal("DecodeMCUDCRefine returned false")
	}
	// Bit is 0 (from data 0x00), so block[0][0] should remain 10
	if blocks[0][0] != 10 {
		t.Errorf("block[0] = %d, want 10 (bit was 0)", blocks[0][0])
	}
}

func TestDecodeMCUACFirst(t *testing.T) {
	// AC table: EOB (symbol 0x00) at code 0 (1 bit)
	acTbl := &domain.HuffTable{
		Bits: [17]uint8{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}
	acTbl.HuffVal[0] = 0x00 // EOB

	acDerived, err := MakeDerivedHuffTable(acTbl)
	if err != nil {
		t.Fatalf("MakeDerivedHuffTable: %v", err)
	}

	data := []byte{0x00, 0x00, 0x00, 0x00}
	var state BitReadWorkingState
	InitBitReader(&state, data)
	var unreadMarker byte
	fillBitBuffer(&state, 0, &unreadMarker)

	permState := BitReadState{
		GetBuffer: state.GetBuffer,
		BitsLeft:  state.BitsLeft,
	}

	savedState := SavableState{}
	block := &domain.Block{}
	insufficientData := false
	restartsToGo := 1

	ok := DecodeMCUACFirst(
		&state, &permState, &savedState, block,
		acDerived,
		1, 63, 0, // Ss=1, Se=63, Al=0
		0, // restartInterval
		&restartsToGo, &insufficientData, &unreadMarker,
	)
	if !ok {
		t.Fatal("DecodeMCUACFirst returned false")
	}
	// EOB received, all AC should be 0
	for k := 1; k < domain.DCTSize2; k++ {
		if block[k] != 0 {
			t.Errorf("block[%d] = %d, want 0 after EOB", k, block[k])
		}
	}
}

func TestDecodeMCUACRefine(t *testing.T) {
	// AC table: EOB (symbol 0x00) at code 0 (1 bit)
	acTbl := &domain.HuffTable{
		Bits: [17]uint8{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}
	acTbl.HuffVal[0] = 0x00 // EOB

	acDerived, err := MakeDerivedHuffTable(acTbl)
	if err != nil {
		t.Fatalf("MakeDerivedHuffTable: %v", err)
	}

	data := []byte{0x00, 0x00, 0x00, 0x00}
	var state BitReadWorkingState
	InitBitReader(&state, data)
	var unreadMarker byte
	fillBitBuffer(&state, 0, &unreadMarker)

	permState := BitReadState{
		GetBuffer: state.GetBuffer,
		BitsLeft:  state.BitsLeft,
	}

	savedState := SavableState{}
	block := &domain.Block{}
	insufficientData := false
	restartsToGo := 1

	ok := DecodeMCUACRefine(
		&state, &permState, &savedState, block,
		acDerived,
		1, 63, 0, // Ss=1, Se=63, Al=0
		0, // restartInterval
		&restartsToGo, &insufficientData, &unreadMarker,
	)
	if !ok {
		t.Fatal("DecodeMCUACRefine returned false")
	}
	// All coefficients should remain 0 (block was all zero, EOB received)
	for k := 1; k < domain.DCTSize2; k++ {
		if block[k] != 0 {
			t.Errorf("block[%d] = %d, want 0", k, block[k])
		}
	}
}

func TestDecodeMCUSequentialInsufficientData(t *testing.T) {
	// When insufficientData is true, DecodeMCUSequential should skip decoding
	dcTbl := &domain.HuffTable{
		Bits: [17]uint8{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}
	dcTbl.HuffVal[0] = 0

	acTbl := &domain.HuffTable{
		Bits: [17]uint8{0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
	}
	acTbl.HuffVal[0] = 0x00

	dcDerived, _ := MakeDerivedHuffTable(dcTbl)
	acDerived, _ := MakeDerivedHuffTable(acTbl)

	var state BitReadWorkingState
	var permState BitReadState
	savedState := SavableState{}
	blocks := make([]domain.Block, 1)
	mcuMembership := []int{0}
	insufficientData := true // all data lost
	var unreadMarker byte
	restartsToGo := 1

	ok := DecodeMCUSequential(
		&state, &permState, &savedState, blocks,
		[]*DerivedHuffTable{dcDerived}, []*DerivedHuffTable{acDerived},
		1, mcuMembership,
		0, &restartsToGo, &insufficientData, &unreadMarker,
	)
	if !ok {
		t.Fatal("DecodeMCUSequential should return true with insufficientData=true")
	}
	// domain.Block should remain all zeros
	for k := 0; k < domain.DCTSize2; k++ {
		if blocks[0][k] != 0 {
			t.Errorf("block[%d] = %d, want 0 (insufficientData)", k, blocks[0][k])
		}
	}
}

func TestGetBits(t *testing.T) {
	var state BitReadWorkingState
	// Load 0xA5 = 10100101 into MSB-aligned 64-bit getBuffer
	state.GetBuffer = 0xA500000000000000
	state.BitsLeft = 32

	// Get top 4 bits: 1010 = 10
	val := GetBits(&state, 4)
	if val != 0xA {
		t.Errorf("GetBits(4) = %d, want 10", val)
	}

	// Get next 4 bits: 0101 = 5
	val = GetBits(&state, 4)
	if val != 5 {
		t.Errorf("GetBits(4) = %d, want 5", val)
	}

	if state.BitsLeft != 24 {
		t.Errorf("BitsLeft = %d, want 24", state.BitsLeft)
	}
}

func TestPeekBits(t *testing.T) {
	var state BitReadWorkingState
	state.GetBuffer = 0xFF00000000000000
	state.BitsLeft = 32

	// Peek 8 bits should give 0xFF without consuming
	val := PeekBits(&state, 8)
	if val != 0xFF {
		t.Errorf("PeekBits(8) = %d, want 255", val)
	}

	if state.BitsLeft != 32 {
		t.Errorf("PeekBits should not consume bits; BitsLeft = %d, want 32", state.BitsLeft)
	}
}

func TestHuffExtendBranchlessMatchesHuffExtend(t *testing.T) {
	for s := 1; s <= 15; s++ {
		for x := 0; x < 1<<uint(s); x++ {
			if got, want := huffExtendBranchless(x, s), HuffExtend(x, s); got != want {
				t.Fatalf("huffExtendBranchless(%d, %d) = %d, want %d", x, s, got, want)
			}
		}
	}
}

func TestFillBitBufferSWARMatchesByteByByte(t *testing.T) {
	// Reference byte-by-byte fillBitBuffer behavior.
	refFill := func(state *BitReadWorkingState, nbits int, unreadMarker *byte) bool {
		const minGetBits = BitBufSize - 7
		getBuffer := state.GetBuffer
		bitsLeft := state.BitsLeft
		data := state.NextInputByte
		bytesInBuffer := state.BytesInBuffer
		if *unreadMarker == 0 {
			for bitsLeft < minGetBits {
				if bytesInBuffer == 0 {
					if bitsLeft > 0 && bitsLeft >= nbits {
						break
					}
					state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
					state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
					return false
				}
				bytesInBuffer--
				c := data[0]
				data = data[1:]
				if c == 0xFF {
					for {
						if bytesInBuffer == 0 {
							if bitsLeft > 0 && bitsLeft >= nbits {
								state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
								state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
								return true
							}
							state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
							state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
							return false
						}
						bytesInBuffer--
						c = data[0]
						data = data[1:]
						if c != 0xFF {
							break
						}
					}
					if c == 0 {
						c = 0xFF
					} else {
						*unreadMarker = c
						break
					}
				}
				getBuffer |= uint64(c) << uint(56-bitsLeft)
				bitsLeft += 8
			}
		}
		if *unreadMarker != 0 && nbits > bitsLeft {
			if bitsLeft < minGetBits {
				bitsLeft = minGetBits
			}
			if nbits > bitsLeft {
				state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
				state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
				return false
			}
		}
		state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
		state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
		return true
	}

	patterns := [][]byte{
		{0x00, 0x00, 0x00, 0x00, 0x11, 0x22, 0x33, 0x44, 0x55},
		{0xFE, 0xFE, 0xFE, 0xFE, 0x22, 0xFE, 0xFE, 0xFE, 0xFE},
		{0x80, 0x80, 0x80, 0x80, 0x33, 0x80, 0x80, 0x80, 0x80},
		{0x01, 0x7F, 0x80, 0xFE, 0x44, 0x55, 0x66, 0x77, 0x88},
		{0xFF, 0x00, 0x12, 0x34, 0x56, 0x78, 0x9A, 0xBC, 0xDE},
		{0x12, 0xFF, 0x00, 0x34, 0x56, 0x78, 0x9A, 0xBC, 0xDE},
		{0x12, 0x34, 0xFF, 0x00, 0x56, 0x78, 0x9A, 0xBC, 0xDE},
		{0x12, 0x34, 0x56, 0xFF, 0x00, 0x78, 0x9A, 0xBC, 0xDE},
		{0xFE, 0xFF, 0x00, 0xFE, 0x11, 0x22, 0x33, 0x44, 0x55},
		{0x00, 0xFF, 0xFE, 0x00, 0x11, 0x22, 0x33, 0x44, 0x55},
		{0x12, 0xFF, 0xD0, 0x34, 0x56, 0x78, 0x9A, 0xBC, 0xDE},
		{0x12, 0x34, 0xFF, 0xD9, 0x56, 0x78, 0x9A, 0xBC, 0xDE},
		{0x12, 0x34, 0x56},
		{0xFF, 0xFF, 0x00, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0x11},
	}

	for _, data := range patterns {
		for initBits := 0; initBits <= 57; initBits++ {
			var initBuf uint64
			if initBits > 0 {
				initBuf = 0x13579BDF2468ACE0 & (^uint64(0) << uint(64-initBits))
			}
			for _, nbits := range []int{0, 1, 8, 15} {
				a := BitReadWorkingState{
					NextInputByte: data,
					BytesInBuffer: len(data),
					GetBuffer:     initBuf,
					BitsLeft:      initBits,
				}
				b := a
				var ma, mb byte
				okA := fillBitBuffer(&a, nbits, &ma)
				okB := refFill(&b, nbits, &mb)
				if okA != okB || ma != mb || a.GetBuffer != b.GetBuffer ||
					a.BitsLeft != b.BitsLeft || a.BytesInBuffer != b.BytesInBuffer ||
					len(a.NextInputByte) != len(b.NextInputByte) {
					t.Fatalf("data=%x initBits=%d nbits=%d: got (%v, %+v, m=%x), want (%v, %+v, m=%x)",
						data, initBits, nbits, okA, a, ma, okB, b, mb)
				}
			}
		}
	}
}
