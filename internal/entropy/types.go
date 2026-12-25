package entropy

import "github.com/dh-kam/djpeg-go/internal/domain"

// Bit-reading constants.
const (
	HuffLookahead = 8  // # of bits of lookahead
	BitBufSize    = 32 // size of buffer in bits
)

// ArithComponent is the per-component information the arithmetic decoder needs.
type ArithComponent struct {
	DCTblNo int // DC statistics table selector
	ACTblNo int // AC statistics table selector
}

// BitReadState holds the persistent bit-reading state (saved across MCUs).
type BitReadState struct {
	GetBuffer uint32 // current bit-extraction buffer
	BitsLeft  int    // # of unused bits in it
}

// SavableState holds entropy decoder state that changes within an MCU
// but must not be updated permanently until MCU completion.
type SavableState struct {
	EOBRUN    uint                       // remaining EOBs in EOBRUN
	LastDCVal [domain.MaxCompsInScan]int // last DC coef for each component
}

// DerivedHuffTable contains the precomputed decoding data for a Huffman table.
// Ported from d_derived_tbl in jdhuff.c.
type DerivedHuffTable struct {
	// MaxCode[l] = largest code of length l (-1 if none).
	// Index 0 is unused; index 17 is a sentinel (0xFFFFF).
	MaxCode [18]int32

	// ValOffset[l] = huffval[] index for 1st symbol of code length l,
	// minus the minimum code of length l.
	ValOffset [17]int32

	// Link to public Huffman table (needed for symbol lookup).
	Pub *domain.HuffTable

	// Lookahead tables: indexed by the next HuffLookahead bits of
	// the input data stream. If the next Huffman code is no more
	// than HuffLookahead bits long, we can obtain its length and
	// the corresponding symbol directly from these tables.
	LookNBits [1 << HuffLookahead]int    // # bits, or 0 if too long
	LookSym   [1 << HuffLookahead]uint8  // symbol, or unused
	lookFast  [1 << HuffLookahead]uint16 // packed (nbits<<8)|sym for single-load lookup
}

// BitReadWorkingState holds working bit-reading state within an MCU.
type BitReadWorkingState struct {
	NextInputByte []byte // next byte(s) to read from source
	BytesInBuffer int    // # of bytes remaining in source buffer
	GetBuffer     uint32 // current bit-extraction buffer
	BitsLeft      int    // # of unused bits in it
}

// HuffExtend extends a Huffman-decoded value to signed.
// This implements Figure F.12 from the JPEG spec.
func HuffExtend(x int, s int) int {
	if x < 1<<uint(s-1) {
		return x + (-1 << uint(s)) + 1
	}
	return x
}

// ArithDCContext holds the DC context conditioning state for arithmetic decoding.
type ArithDCContext struct {
	LastDCVal [domain.MaxCompsInScan]int
	DCContext [domain.MaxCompsInScan]int
}

// ArithEntropyState holds the state for arithmetic decoding.
type ArithEntropyState struct {
	C            int32 // C register
	A            int32 // A register
	Ct           int   // bit shift counter
	LastDCVal    [domain.MaxCompsInScan]int
	DCContext    [domain.MaxCompsInScan]int
	RestartsToGo uint

	// Statistics areas
	DCStats [domain.NumArithTbls][]byte
	ACStats [domain.NumArithTbls][]byte

	// Statistics bin for coding with fixed probability 0.5
	FixedBin [4]byte
}
