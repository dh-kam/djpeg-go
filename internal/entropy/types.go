package entropy

import "github.com/dh-kam/djpeg-go/internal/domain"

// Bit-reading constants.
const (
	HuffLookahead = 10 // # of bits of lookahead
	BitBufSize    = 64 // size of MSB-aligned bit buffer in bits
)

// ArithComponent is the per-component information the arithmetic decoder needs.
type ArithComponent struct {
	DCTblNo int // DC statistics table selector
	ACTblNo int // AC statistics table selector
}

// BitReadState holds the persistent bit-reading state (saved across MCUs).
// GetBuffer is MSB-aligned: the top BitsLeft bits (0..64) hold the unread bits
// and the bottom (64 - BitsLeft) bits are always zero.
type BitReadState struct {
	GetBuffer uint64 // current MSB-aligned bit-extraction buffer
	BitsLeft  int    // # of unused bits in it
}

// SavableState holds entropy decoder state that changes within an MCU
// but must not be updated permanently until MCU completion.
type SavableState struct {
	EOBRUN    uint                       // remaining EOBs in EOBRUN
	LastDCVal [domain.MaxCompsInScan]int // last DC coef for each component
}

// DerivedHuffTable contains the precomputed decoding data for a Huffman table.
// Ported from d_derived_tbl in jdhuff.c with 64-bit left-justified max codes
// and combined sequential AC+extra-bits lookup.
type DerivedHuffTable struct {
	// MaxCode[l] = largest code of length l (-1 if none).
	// Index 0 is unused; index 17 is a sentinel (0xFFFFF).
	MaxCode [18]int32

	// maxCodeLJ[l] = left-justified 16-bit upper bound for code length l
	// (-1 if none; maxCodeLJ[17] = 0x7FFFFFFF).
	maxCodeLJ [18]int32

	// ValOffset[l] = huffval[] index for 1st symbol of code length l,
	// minus the minimum code of length l.
	ValOffset [17]int32

	// Link to public Huffman table (embedded in pubStorage for tables built by
	// MakeDerivedHuffTableForClass so callers need not heap-copy HuffTable).
	Pub        *domain.HuffTable
	pubStorage domain.HuffTable

	// Lookahead table for symbol-only decoding (DC and progressive):
	// packed (nbits<<8)|sym, or 0 if code length > HuffLookahead.
	lookFast [1 << HuffLookahead]uint16

	// Combined sequential AC+extra-bits lookahead table:
	//   - low byte nb != 0:
	//       bits 31..16 = int16(decoded AC value); 0 means sequential EOB.
	//       bits 15..8  = zero run (0..15)
	//       bits 7..0   = total bits consumed (codeLen + extraBits, 1..HuffLookahead)
	//   - low byte == 0 and bits 15..8 (l) != 0:
	//       Huffman-only hit (ZRL 0xF0 or codeLen+size > HuffLookahead):
	//       bits 23..16 = raw symbol byte, bits 15..8 = code length l
	//   - entry == 0: code length > HuffLookahead (use maxCodeLJ)
	acFast [1 << HuffLookahead]int32
}

// LookaheadNBits returns the lookahead code length for prefix look (or 0 if > HuffLookahead).
func (d *DerivedHuffTable) LookaheadNBits(look int) int {
	return int(d.lookFast[look] >> 8)
}

// LookaheadSym returns the lookahead symbol for prefix look.
func (d *DerivedHuffTable) LookaheadSym(look int) uint8 {
	return uint8(d.lookFast[look] & 0xFF)
}

// BitReadWorkingState holds working bit-reading state within an MCU.
// GetBuffer is MSB-aligned: the top BitsLeft bits hold the unread bits and the
// remaining lower bits are always zero.
type BitReadWorkingState struct {
	NextInputByte []byte // next byte(s) to read from source
	BytesInBuffer int    // # of bytes remaining in source buffer
	GetBuffer     uint64 // current MSB-aligned bit-extraction buffer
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
