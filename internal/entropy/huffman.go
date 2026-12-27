package entropy

import (
	"encoding/binary"
	"errors"
	"sync"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

// Errors returned by the Huffman decoder.
var (
	ErrBadHuffTable = errors.New("jpeg: bad Huffman table")
	ErrHitMarker    = errors.New("jpeg: hit marker in compressed data")
	ErrHuffBadCode  = errors.New("jpeg: bad Huffman code")
	ErrSuspension   = errors.New("jpeg: data source suspension")
)

// naturalOrder80 is a compact L1-friendly [80]uint8 mirror of domain.NaturalOrder
// (64 zigzag positions + 16 guard entries mapping to index 63).
var naturalOrder80 = [80]uint8{
	0, 1, 8, 16, 9, 2, 3, 10,
	17, 24, 32, 25, 18, 11, 4, 5,
	12, 19, 26, 33, 40, 48, 41, 34,
	27, 20, 13, 6, 7, 14, 21, 28,
	35, 42, 49, 56, 57, 50, 43, 36,
	29, 22, 15, 23, 30, 37, 44, 51,
	58, 59, 52, 45, 38, 31, 39, 46,
	53, 60, 61, 54, 47, 55, 62, 63,
	63, 63, 63, 63, 63, 63, 63, 63,
	63, 63, 63, 63, 63, 63, 63, 63,
}

// naturalOrder128 pads naturalOrder80 to 128 bytes so naturalOrder128[k&127]
// eliminates bounds checks in the hottest AC coefficient write path.
var naturalOrder128 = [128]uint8{
	0, 1, 8, 16, 9, 2, 3, 10,
	17, 24, 32, 25, 18, 11, 4, 5,
	12, 19, 26, 33, 40, 48, 41, 34,
	27, 20, 13, 6, 7, 14, 21, 28,
	35, 42, 49, 56, 57, 50, 43, 36,
	29, 22, 15, 23, 30, 37, 44, 51,
	58, 59, 52, 45, 38, 31, 39, 46,
	53, 60, 61, 54, 47, 55, 62, 63,
	63, 63, 63, 63, 63, 63, 63, 63,
	63, 63, 63, 63, 63, 63, 63, 63,
	63, 63, 63, 63, 63, 63, 63, 63,
	63, 63, 63, 63, 63, 63, 63, 63,
	63, 63, 63, 63, 63, 63, 63, 63,
	63, 63, 63, 63, 63, 63, 63, 63,
	63, 63, 63, 63, 63, 63, 63, 63,
	63, 63, 63, 63, 63, 63, 63, 63,
}

// extendOffset[s] = (-1 << s) + 1 for branchless MSB-aligned sign extension.
var extendOffset = [16]int{
	0,
	(-1 << 1) + 1, (-1 << 2) + 1, (-1 << 3) + 1, (-1 << 4) + 1,
	(-1 << 5) + 1, (-1 << 6) + 1, (-1 << 7) + 1, (-1 << 8) + 1,
	(-1 << 9) + 1, (-1 << 10) + 1, (-1 << 11) + 1, (-1 << 12) + 1,
	(-1 << 13) + 1, (-1 << 14) + 1, (-1 << 15) + 1,
}

// Prebuilt immutable ITU-T T.81 Annex K standard derived tables (read-only).
var (
	stdDerivedLumaDC   *DerivedHuffTable
	stdDerivedChromaDC *DerivedHuffTable
	stdDerivedLumaAC   *DerivedHuffTable
	stdDerivedChromaAC *DerivedHuffTable
)

func init() {
	makeStd := func(bits [17]uint8, vals []uint8, isDC bool) *DerivedHuffTable {
		var h domain.HuffTable
		h.Bits = bits
		copy(h.HuffVal[:], vals)
		d, err := buildDerivedHuffTable(&h, isDC)
		if err != nil {
			panic(err)
		}
		return d
	}

	stdDerivedLumaDC = makeStd(
		[17]uint8{0, 0, 1, 5, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0, 0, 0},
		[]uint8{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11},
		true,
	)
	stdDerivedChromaDC = makeStd(
		[17]uint8{0, 0, 3, 1, 1, 1, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0},
		[]uint8{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11},
		true,
	)
	stdDerivedLumaAC = makeStd(
		[17]uint8{0, 0, 2, 1, 3, 3, 2, 4, 3, 5, 5, 4, 4, 0, 0, 1, 0x7d},
		[]uint8{
			0x01, 0x02, 0x03, 0x00, 0x04, 0x11, 0x05, 0x12,
			0x21, 0x31, 0x41, 0x06, 0x13, 0x51, 0x61, 0x07,
			0x22, 0x71, 0x14, 0x32, 0x81, 0x91, 0xa1, 0x08,
			0x23, 0x42, 0xb1, 0xc1, 0x15, 0x52, 0xd1, 0xf0,
			0x24, 0x33, 0x62, 0x72, 0x82, 0x09, 0x0a, 0x16,
			0x17, 0x18, 0x19, 0x1a, 0x25, 0x26, 0x27, 0x28,
			0x29, 0x2a, 0x34, 0x35, 0x36, 0x37, 0x38, 0x39,
			0x3a, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48, 0x49,
			0x4a, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58, 0x59,
			0x5a, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68, 0x69,
			0x6a, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78, 0x79,
			0x7a, 0x83, 0x84, 0x85, 0x86, 0x87, 0x88, 0x89,
			0x8a, 0x92, 0x93, 0x94, 0x95, 0x96, 0x97, 0x98,
			0x99, 0x9a, 0xa2, 0xa3, 0xa4, 0xa5, 0xa6, 0xa7,
			0xa8, 0xa9, 0xaa, 0xb2, 0xb3, 0xb4, 0xb5, 0xb6,
			0xb7, 0xb8, 0xb9, 0xba, 0xc2, 0xc3, 0xc4, 0xc5,
			0xc6, 0xc7, 0xc8, 0xc9, 0xca, 0xd2, 0xd3, 0xd4,
			0xd5, 0xd6, 0xd7, 0xd8, 0xd9, 0xda, 0xe1, 0xe2,
			0xe3, 0xe4, 0xe5, 0xe6, 0xe7, 0xe8, 0xe9, 0xea,
			0xf1, 0xf2, 0xf3, 0xf4, 0xf5, 0xf6, 0xf7, 0xf8,
			0xf9, 0xfa,
		},
		false,
	)
	stdDerivedChromaAC = makeStd(
		[17]uint8{0, 0, 2, 1, 2, 4, 4, 3, 4, 7, 5, 4, 4, 0, 1, 2, 0x77},
		[]uint8{
			0x00, 0x01, 0x02, 0x03, 0x11, 0x04, 0x05, 0x21,
			0x31, 0x06, 0x12, 0x41, 0x51, 0x07, 0x61, 0x71,
			0x13, 0x22, 0x32, 0x81, 0x08, 0x14, 0x42, 0x91,
			0xa1, 0xb1, 0xc1, 0x09, 0x23, 0x33, 0x52, 0xf0,
			0x15, 0x62, 0x72, 0xd1, 0x0a, 0x16, 0x24, 0x34,
			0xe1, 0x25, 0xf1, 0x17, 0x18, 0x19, 0x1a, 0x26,
			0x27, 0x28, 0x29, 0x2a, 0x35, 0x36, 0x37, 0x38,
			0x39, 0x3a, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48,
			0x49, 0x4a, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58,
			0x59, 0x5a, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68,
			0x69, 0x6a, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78,
			0x79, 0x7a, 0x82, 0x83, 0x84, 0x85, 0x86, 0x87,
			0x88, 0x89, 0x8a, 0x92, 0x93, 0x94, 0x95, 0x96,
			0x97, 0x98, 0x99, 0x9a, 0xa2, 0xa3, 0xa4, 0xa5,
			0xa6, 0xa7, 0xa8, 0xa9, 0xaa, 0xb2, 0xb3, 0xb4,
			0xb5, 0xb6, 0xb7, 0xb8, 0xb9, 0xba, 0xc2, 0xc3,
			0xc4, 0xc5, 0xc6, 0xc7, 0xc8, 0xc9, 0xca, 0xd2,
			0xd3, 0xd4, 0xd5, 0xd6, 0xd7, 0xd8, 0xd9, 0xda,
			0xe2, 0xe3, 0xe4, 0xe5, 0xe6, 0xe7, 0xe8, 0xe9,
			0xea, 0xf2, 0xf3, 0xf4, 0xf5, 0xf6, 0xf7, 0xf8,
			0xf9, 0xfa,
		},
		false,
	)
}

func matchesStdHuff(htbl *domain.HuffTable, std *DerivedHuffTable) bool {
	if htbl.Bits != std.pubStorage.Bits {
		return false
	}
	n := 0
	for l := 1; l <= 16; l++ {
		n += int(htbl.Bits[l])
	}
	for i := 0; i < n; i++ {
		if htbl.HuffVal[i] != std.pubStorage.HuffVal[i] {
			return false
		}
	}
	return true
}

// MakeDerivedHuffTable computes the derived values for a Huffman table.
// This routine also performs some validation checks on the table.
// Ported from jpeg_make_d_derived_tbl in jdhuff.c.
func MakeDerivedHuffTable(htbl *domain.HuffTable) (*DerivedHuffTable, error) {
	return MakeDerivedHuffTableForClass(htbl, false)
}

// MakeDerivedHuffTableForClass computes the derived Huffman table and, when
// isDC is true, verifies that all symbols are valid DC categories (0..15).
func MakeDerivedHuffTableForClass(htbl *domain.HuffTable, isDC bool) (*DerivedHuffTable, error) {
	if htbl == nil {
		return nil, ErrBadHuffTable
	}
	if isDC {
		if matchesStdHuff(htbl, stdDerivedLumaDC) {
			return stdDerivedLumaDC, nil
		}
		if matchesStdHuff(htbl, stdDerivedChromaDC) {
			return stdDerivedChromaDC, nil
		}
	} else {
		if matchesStdHuff(htbl, stdDerivedLumaAC) {
			return stdDerivedLumaAC, nil
		}
		if matchesStdHuff(htbl, stdDerivedChromaAC) {
			return stdDerivedChromaAC, nil
		}
	}
	return buildDerivedHuffTable(htbl, isDC)
}

var derivedHuffPool = sync.Pool{
	New: func() any {
		return new(DerivedHuffTable)
	},
}

// ReleaseDerivedHuffTable returns a custom derived Huffman table allocated by
// MakeDerivedHuffTableForClass to the internal pool. Prebuilt standard Annex K
// singletons are ignored safely.
func ReleaseDerivedHuffTable(dtbl *DerivedHuffTable) {
	if dtbl == nil ||
		dtbl == stdDerivedLumaDC ||
		dtbl == stdDerivedChromaDC ||
		dtbl == stdDerivedLumaAC ||
		dtbl == stdDerivedChromaAC {
		return
	}
	dtbl.Pub = nil
	derivedHuffPool.Put(dtbl)
}

func buildDerivedHuffTable(htbl *domain.HuffTable, isDC bool) (*DerivedHuffTable, error) {
	// Figure C.1: make table of Huffman code length for each symbol.
	var huffSize [257]uint8
	p := 0
	for l := 1; l <= 16; l++ {
		i := int(htbl.Bits[l])
		if i < 0 || p+i > 256 {
			return nil, ErrBadHuffTable
		}
		for j := 0; j < i; j++ {
			huffSize[p] = uint8(l)
			p++
		}
	}
	numSymbols := p
	if isDC {
		for i := 0; i < numSymbols; i++ {
			if htbl.HuffVal[i] > 15 {
				return nil, ErrBadHuffTable
			}
		}
	}

	// Figure C.2: generate the codes themselves and validate the code tree.
	var huffCode [257]uint16
	code := uint(0)
	si := 0
	if numSymbols > 0 {
		si = int(huffSize[0])
	}
	p = 0
	for p < numSymbols {
		for p < numSymbols && int(huffSize[p]) == si {
			huffCode[p] = uint16(code)
			code++
			p++
		}
		if int64(code) >= (int64(1) << uint(si)) {
			return nil, ErrBadHuffTable
		}
		code <<= 1
		si++
	}

	dtbl := derivedHuffPool.Get().(*DerivedHuffTable)
	dtbl.lookFast = [1 << HuffLookahead]uint16{}
	if !isDC {
		dtbl.acFast = [1 << HuffLookahead]int32{}
	}
	dtbl.pubStorage = *htbl
	dtbl.Pub = &dtbl.pubStorage

	// Figure F.15: generate decoding tables for bit-sequential decoding and
	// 16-bit left-justified upper bounds for inline slow-path lookup.
	p = 0
	for l := 1; l <= 16; l++ {
		if htbl.Bits[l] != 0 {
			dtbl.ValOffset[l] = int32(p) - int32(huffCode[p])
			p += int(htbl.Bits[l])
			mc := int32(huffCode[p-1])
			dtbl.MaxCode[l] = mc
			dtbl.maxCodeLJ[l] = ((mc + 1) << uint(16-l)) - 1
		} else {
			dtbl.MaxCode[l] = -1
			dtbl.maxCodeLJ[l] = -1
		}
	}
	dtbl.MaxCode[17] = 0xFFFFF
	dtbl.maxCodeLJ[17] = 0x7FFFFFFF

	// Compute symbol-only lookahead table (DC & progressive) and combined
	// sequential AC+extra-bits lookahead table.
	p = 0
	for l := 1; l <= HuffLookahead; l++ {
		for i := 0; i < int(htbl.Bits[l]); i++ {
			base := int(huffCode[p]) << uint(HuffLookahead-l)
			sym := htbl.HuffVal[p]
			packed := uint16(l)<<8 | uint16(sym)
			span := 1 << uint(HuffLookahead-l)
			for idx := base; idx < base+span; idx++ {
				dtbl.lookFast[idx] = packed
			}

			if !isDC {
				r := int(sym >> 4)
				s := int(sym & 15)
				if s != 0 {
					if l+s <= HuffLookahead {
						extraSpan := 1 << uint(HuffLookahead-l-s)
						extraCount := 1 << uint(s)
						for x := 0; x < extraCount; x++ {
							val := int16(HuffExtend(x, s))
							entry := (int32(val) << 16) | (int32(r) << 8) | int32(l+s)
							start := base + x*extraSpan
							for idx := start; idx < start+extraSpan; idx++ {
								dtbl.acFast[idx] = entry
							}
						}
					} else {
						// Huffman-only hit: low byte 0, bits 15..8 = l, bits 23..16 = sym.
						entry := (int32(sym) << 16) | (int32(l) << 8)
						for idx := base; idx < base+span; idx++ {
							dtbl.acFast[idx] = entry
						}
					}
				} else if r != 15 {
					// Sequential EOB: top 16 bits == 0, low byte == l.
					entry := int32(l)
					for idx := base; idx < base+span; idx++ {
						dtbl.acFast[idx] = entry
					}
				} else {
					// ZRL (0xF0): Huffman-only hit.
					entry := (int32(sym) << 16) | (int32(l) << 8)
					for idx := base; idx < base+span; idx++ {
						dtbl.acFast[idx] = entry
					}
				}
			}
			p++
		}
	}

	return dtbl, nil
}

// fillBitBuffer loads up the bit buffer to a depth of at least nbits.
// Returns true on success, or false if suspension (in which case the state may
// be partially updated). When *unreadMarker != 0 and nbits > bitsLeft, zero
// bits are stuffed and *insufficientData is latched to true (matching jdhuff.c).
// Ported from jpeg_fill_bit_buffer in jdhuff.c.
func fillBitBuffer(state *BitReadWorkingState, nbits int, unreadMarker *byte) bool {
	return fillBitBufferFlag(state, nbits, unreadMarker, nil)
}

func fillBitBufferFlag(state *BitReadWorkingState, nbits int, unreadMarker *byte, insufficientData *bool) bool {
	if state == nil || unreadMarker == nil {
		return false
	}
	const minGetBits = BitBufSize - 7 // 57 for 64-bit buffer

	getBuffer := state.GetBuffer
	bitsLeft := state.BitsLeft
	if bitsLeft <= 0 {
		bitsLeft = 0
		getBuffer = 0
	} else if bitsLeft > BitBufSize {
		bitsLeft = BitBufSize
	}

	data := state.NextInputByte
	bytesInBuffer := state.BytesInBuffer
	if bytesInBuffer < 0 {
		bytesInBuffer = 0
	}
	if bytesInBuffer > len(data) {
		bytesInBuffer = len(data)
	}

	if *unreadMarker == 0 {
		// Fast 4-byte SWAR refill: reads the exact same number of bytes as the
		// byte-by-byte loop below whenever no byte is 0xFF.
		for bitsLeft <= 32 && bytesInBuffer >= 4 {
			v := binary.BigEndian.Uint32(data)
			if ((^v - 0x01010101) & v & 0x80808080) != 0 {
				break
			}
			getBuffer |= uint64(v) << uint(32-bitsLeft)
			bitsLeft += 32
			data = data[4:]
			bytesInBuffer -= 4
		}

		for bitsLeft < minGetBits {
			if bytesInBuffer == 0 {
				if bitsLeft > 0 && bitsLeft >= nbits {
					break
				}
				state.GetBuffer = getBuffer
				state.BitsLeft = bitsLeft
				state.NextInputByte = data
				state.BytesInBuffer = bytesInBuffer
				return false
			}

			// Slow path: read byte-by-byte with marker detection
			bytesInBuffer--
			c := data[0]
			data = data[1:]

			if c == 0xFF {
				for {
					if bytesInBuffer == 0 {
						if bitsLeft > 0 && bitsLeft >= nbits {
							state.GetBuffer = getBuffer
							state.BitsLeft = bitsLeft
							state.NextInputByte = data
							state.BytesInBuffer = bytesInBuffer
							return true
						}
						state.GetBuffer = getBuffer
						state.BitsLeft = bitsLeft
						state.NextInputByte = data
						state.BytesInBuffer = bytesInBuffer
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
		if insufficientData != nil {
			*insufficientData = true
		}
		if bitsLeft < minGetBits {
			// Lower (64 - bitsLeft) bits are already zero in MSB-aligned layout.
			bitsLeft = minGetBits
		}
		if nbits > bitsLeft {
			state.GetBuffer = getBuffer
			state.BitsLeft = bitsLeft
			state.NextInputByte = data
			state.BytesInBuffer = bytesInBuffer
			return false
		}
	}

	state.GetBuffer = getBuffer
	state.BitsLeft = bitsLeft
	state.NextInputByte = data
	state.BytesInBuffer = bytesInBuffer
	return true
}

// huffExtendBranchless is HuffExtend without a data-dependent branch; kept for
// compatibility with unit tests and progressive paths. Requires 1 <= s <= 15.
func huffExtendBranchless(x, s int) int {
	return x + (((x - (1 << uint(s-1))) >> 63) & ((-1 << uint(s)) + 1))
}

// huffDecode decodes a Huffman code that is longer than HuffLookahead bits.
// Returns the decoded symbol, or -1 on error.
// Ported from jpeg_huff_decode in jdhuff.c.
func huffDecode(state *BitReadWorkingState, htbl *DerivedHuffTable, minBits int, unreadMarker *byte, insufficientData *bool) (int, error) {
	if state == nil || htbl == nil || htbl.Pub == nil || unreadMarker == nil || minBits < 1 || minBits > 16 {
		return -1, ErrSuspension
	}
	if state.BitsLeft <= 0 {
		state.BitsLeft = 0
		state.GetBuffer = 0
	}
	l := minBits

	// Ensure we have minBits bits available
	if state.BitsLeft < l {
		if !fillBitBufferFlag(state, l, unreadMarker, insufficientData) {
			return -1, ErrSuspension
		}
		// The input may end without a marker after a few bits; fillBitBuffer
		// then reports success with fewer than l bits buffered.
		if state.BitsLeft < l {
			return -1, ErrSuspension
		}
	}

	// Fetch minBits bits from MSB-aligned buffer
	getBuffer := state.GetBuffer
	bitsLeft := state.BitsLeft
	code := int(getBuffer >> uint(64-l))
	getBuffer <<= uint(l) & 63
	bitsLeft -= l

	// Collect the rest of the Huffman code one bit at a time (Figure F.16).
	for l <= 16 && code > int(htbl.MaxCode[l]) {
		code <<= 1
		if bitsLeft < 1 {
			state.GetBuffer = getBuffer
			state.BitsLeft = bitsLeft
			if !fillBitBufferFlag(state, 1, unreadMarker, insufficientData) || state.BitsLeft < 1 {
				return -1, ErrSuspension
			}
			getBuffer = state.GetBuffer
			bitsLeft = state.BitsLeft
		}
		code |= int(getBuffer >> 63)
		getBuffer <<= 1
		bitsLeft--
		l++
	}

	// Update state
	state.GetBuffer = getBuffer
	state.BitsLeft = bitsLeft

	// With garbage input we may reach the sentinel value l = 17.
	if l > 16 {
		return 0, ErrHuffBadCode
	}

	idx := code + int(htbl.ValOffset[l])
	if idx < 0 || idx >= len(htbl.Pub.HuffVal) {
		return 0, ErrHuffBadCode
	}
	return int(htbl.Pub.HuffVal[idx]), nil
}

// HuffDecodeFast decodes the next Huffman symbol from the bitstream using
// the derived table.
func HuffDecodeFast(state *BitReadWorkingState, htbl *DerivedHuffTable, unreadMarker *byte) (int, error) {
	return huffDecodeFast(state, htbl, unreadMarker, nil)
}

func huffDecodeFast(state *BitReadWorkingState, htbl *DerivedHuffTable, unreadMarker *byte, insufficientData *bool) (int, error) {
	if state == nil || htbl == nil || htbl.Pub == nil || unreadMarker == nil {
		return -1, ErrSuspension
	}
	if state.BitsLeft <= 0 {
		state.BitsLeft = 0
		state.GetBuffer = 0
	}
	getBuffer := state.GetBuffer
	bitsLeft := state.BitsLeft

	if bitsLeft < HuffLookahead {
		if !fillBitBufferFlag(state, 0, unreadMarker, insufficientData) {
			return -1, ErrSuspension
		}
		getBuffer = state.GetBuffer
		bitsLeft = state.BitsLeft
		if bitsLeft < HuffLookahead {
			return huffDecode(state, htbl, 1, unreadMarker, insufficientData)
		}
	}

	entry := htbl.lookFast[getBuffer>>(64-HuffLookahead)]
	if nb := int(entry >> 8); nb != 0 {
		state.GetBuffer = getBuffer << (uint(nb) & 63)
		state.BitsLeft = bitsLeft - nb
		return int(entry & 0xFF), nil
	}
	state.GetBuffer = getBuffer
	state.BitsLeft = bitsLeft
	return huffDecode(state, htbl, HuffLookahead+1, unreadMarker, insufficientData)
}

// DecodeMCUSequential decodes one MCU's worth of Huffman-compressed
// coefficients for sequential (non-progressive) JPEG, full-size blocks.
// Ported from decode_mcu in jdhuff.c with 64-bit MSB-aligned bit buffer and
// combined sequential AC+extra-bits lookahead.
func DecodeMCUSequential(
	state *BitReadWorkingState,
	permState *BitReadState,
	savedState *SavableState,
	blocks []domain.Block,
	dcTables []*DerivedHuffTable,
	acTables []*DerivedHuffTable,
	blocksInMCU int,
	mcuMembership []int,
	restartInterval int,
	restartsToGo *int,
	insufficientData *bool,
	unreadMarker *byte,
) bool {
	if restartInterval != 0 {
		if restartsToGo == nil || *restartsToGo <= 0 {
			return false
		}
	}
	var dirty uint16
	_, ok := DecodeMCUSequentialFast(
		state, permState, savedState, blocks,
		dcTables, acTables, blocksInMCU, mcuMembership,
		&dirty, insufficientData, unreadMarker,
	)
	if !ok {
		return false
	}
	if restartInterval != 0 {
		*restartsToGo--
	}
	return true
}

// DecodeMCUSequentialFast decodes one sequential MCU into blocks[0:blocksInMCU],
// performing sparse block clearing driven by *dirtyMask and returning a bitmask
// of DC-only blocks (bit b == 1 iff block b has all AC coefficients zero).
//
// Callers may reuse blocks across MCUs without pre-clearing as long as they
// preserve *dirtyMask (initialized to 0 when blocks is zeroed). On return,
// *dirtyMask has bit b set iff block b may contain non-zero AC coefficients.
func DecodeMCUSequentialFast(
	state *BitReadWorkingState,
	permState *BitReadState,
	savedState *SavableState,
	blocks []domain.Block,
	dcTables []*DerivedHuffTable,
	acTables []*DerivedHuffTable,
	blocksInMCU int,
	mcuMembership []int,
	dirtyMask *uint16,
	insufficientData *bool,
	unreadMarker *byte,
) (dcOnlyMask uint16, ok bool) {
	if state == nil || permState == nil || savedState == nil ||
		dirtyMask == nil || insufficientData == nil || unreadMarker == nil {
		return 0, false
	}
	if blocksInMCU < 0 || blocksInMCU > domain.MaxBlocksInMCU ||
		blocksInMCU > len(blocks) || blocksInMCU > len(dcTables) ||
		blocksInMCU > len(acTables) || blocksInMCU > len(mcuMembership) {
		return 0, false
	}
	prevDirty := *dirtyMask
	if *insufficientData {
		for blkn := 0; blkn < blocksInMCU; blkn++ {
			if prevDirty&(1<<uint(blkn)) != 0 {
				blocks[blkn] = domain.Block{}
			} else {
				blocks[blkn][0] = 0
			}
		}
		*dirtyMask = 0
		return uint16((1 << uint(blocksInMCU)) - 1), true
	}

	getBuffer := permState.GetBuffer
	bitsLeft := permState.BitsLeft
	if bitsLeft <= 0 {
		bitsLeft = 0
		getBuffer = 0
	} else if bitsLeft > BitBufSize {
		bitsLeft = BitBufSize
	}
	bytesInBuffer := state.BytesInBuffer
	if bytesInBuffer < 0 {
		bytesInBuffer = 0
	}
	if bytesInBuffer > len(state.NextInputByte) {
		bytesInBuffer = len(state.NextInputByte)
	}
	data := state.NextInputByte[:bytesInBuffer]
	state.GetBuffer = getBuffer
	state.BitsLeft = bitsLeft
	state.BytesInBuffer = bytesInBuffer

	saved := *savedState
	var curDCOnly uint16
	var curDirty uint16
	var blkn int

	for blkn = 0; blkn < blocksInMCU; blkn++ {
		block := &blocks[blkn]
		if prevDirty&(1<<uint(blkn)) != 0 {
			*block = domain.Block{}
		} else {
			block[0] = 0
		}
		htbl := dcTables[blkn]
		if htbl == nil || htbl.Pub == nil {
			goto failMCU
		}

		// Ensure at least 32 bits (>= maxHuffLen(16) + maxExtra(15)) in the
		// 64-bit MSB-aligned bit buffer with a single branchless SWAR refill.
		if bitsLeft < 32 {
			if *unreadMarker == 0 && len(data) >= 4 {
				v := binary.BigEndian.Uint32(data)
				if ((^v - 0x01010101) & v & 0x80808080) == 0 {
					getBuffer |= uint64(v) << (uint(32-bitsLeft) & 63)
					bitsLeft += 32
					data = data[4:]
				}
			}
			if bitsLeft < 32 && *unreadMarker == 0 && len(data) > 0 {
				state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
				state.NextInputByte, state.BytesInBuffer = data, len(data)
				_ = fillBitBufferFlag(state, 0, unreadMarker, insufficientData)
				getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
				data = state.NextInputByte[:state.BytesInBuffer]
			}
		}

		// Section F.2.2.1: decode the DC coefficient difference.
		var s int
		if bitsLeft >= 32 {
			entry := htbl.lookFast[getBuffer>>(64-HuffLookahead)]
			if nb := int(entry >> 8); nb != 0 {
				getBuffer <<= uint(nb) & 63
				bitsLeft -= nb
				s = int(entry & 0xFF)
			} else {
				code16 := int32(getBuffer >> 48)
				l := HuffLookahead + 1
				for code16 > htbl.maxCodeLJ[l] {
					l++
				}
				if l <= 16 {
					code := int(getBuffer >> uint(64-l))
					getBuffer <<= uint(l) & 63
					bitsLeft -= l
					idx := code + int(htbl.ValOffset[l])
					if idx >= 0 && idx < len(htbl.Pub.HuffVal) {
						s = int(htbl.Pub.HuffVal[idx])
					}
				} else {
					state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
					state.NextInputByte, state.BytesInBuffer = data, len(data)
					sym, err := huffDecode(state, htbl, HuffLookahead+1, unreadMarker, insufficientData)
					getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
					data = state.NextInputByte[:state.BytesInBuffer]
					if err != nil {
						if err != ErrHuffBadCode {
							goto failMCU
						}
						sym = 0
					}
					s = sym
				}
			}
			if s > 15 {
				goto failMCU
			}
			if s != 0 {
				if bitsLeft < s {
					state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
					state.NextInputByte, state.BytesInBuffer = data, len(data)
					okFill := fillBitBufferFlag(state, s, unreadMarker, insufficientData)
					getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
					data = state.NextInputByte[:state.BytesInBuffer]
					if !okFill || bitsLeft < s {
						goto failMCU
					}
				}
				neg := int(^int64(getBuffer) >> 63)
				r := int(getBuffer >> (uint(64-s) & 63))
				getBuffer <<= uint(s) & 15
				bitsLeft -= s
				s = r + (neg & extendOffset[s&15])
			}
		} else {
			state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
			state.NextInputByte, state.BytesInBuffer = data, len(data)
			sym, err := huffDecodeFast(state, htbl, unreadMarker, insufficientData)
			getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
			data = state.NextInputByte[:state.BytesInBuffer]
			if err != nil {
				if err != ErrHuffBadCode {
					goto failMCU
				}
				sym = 0
			}
			s = sym
			if s > 15 {
				goto failMCU
			}
			if s != 0 {
				if bitsLeft < s {
					state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
					state.NextInputByte, state.BytesInBuffer = data, len(data)
					okFill := fillBitBufferFlag(state, s, unreadMarker, insufficientData)
					getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
					data = state.NextInputByte[:state.BytesInBuffer]
					if !okFill || bitsLeft < s {
						goto failMCU
					}
				}
				neg := int(^int64(getBuffer) >> 63)
				r := int(getBuffer >> (uint(64-s) & 63))
				getBuffer <<= uint(s) & 15
				bitsLeft -= s
				s = r + (neg & extendOffset[s&15])
			}
		}

		ci := mcuMembership[blkn]
		if ci < 0 || ci >= len(saved.LastDCVal) {
			goto failMCU
		}
		s += saved.LastDCVal[ci]
		saved.LastDCVal[ci] = s
		block[0] = domain.JCOEF(s)

		// Section F.2.2.2: decode the AC coefficients.
		htbl = acTables[blkn]
		if htbl == nil || htbl.Pub == nil {
			goto failMCU
		}
		acFast := &htbl.acFast
		dcOnly := false
		for k := 1; k < domain.DCTSize2; k++ {
			if bitsLeft < 32 {
				if *unreadMarker == 0 && len(data) >= 4 {
					v := binary.BigEndian.Uint32(data)
					if ((^v - 0x01010101) & v & 0x80808080) == 0 {
						getBuffer |= uint64(v) << (uint(32-bitsLeft) & 63)
						bitsLeft += 32
						data = data[4:]
					}
				}
				if bitsLeft < 32 && *unreadMarker == 0 && len(data) > 0 {
					state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
					state.NextInputByte, state.BytesInBuffer = data, len(data)
					_ = fillBitBufferFlag(state, 0, unreadMarker, insufficientData)
					getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
					data = state.NextInputByte[:state.BytesInBuffer]
				}
			}

			if bitsLeft >= 32 {
				e := acFast[getBuffer>>(64-HuffLookahead)]
				if nb := int(e & 0xFF); nb != 0 {
					getBuffer <<= uint(nb) & 63
					bitsLeft -= nb
					val := domain.JCOEF(e >> 16)
					if val == 0 {
						dcOnly = k == 1
						break
					}
					k += int((e >> 8) & 15)
					block[naturalOrder128[k&127]&63] = val
					continue
				}
				if l := int((e >> 8) & 0xFF); l != 0 {
					getBuffer <<= uint(l) & 63
					bitsLeft -= l
					sym := int((e >> 16) & 0xFF)
					r := (sym >> 4) & 15
					s = sym & 15
					if s != 0 {
						k += r
						neg := int(^int64(getBuffer) >> 63)
						v := int(getBuffer >> (uint(64-s) & 63))
						getBuffer <<= uint(s) & 15
						bitsLeft -= s
						block[naturalOrder128[k&127]&63] = domain.JCOEF(v + (neg & extendOffset[s]))
						continue
					}
					if r != 15 {
						dcOnly = k == 1
						break
					}
					k += 15
					continue
				}
				// Long Huffman code (> HuffLookahead bits), inline via maxCodeLJ.
				code16 := int32(getBuffer >> 48)
				l := HuffLookahead + 1
				for code16 > htbl.maxCodeLJ[l] {
					l++
				}
				if l <= 16 {
					code := int(getBuffer >> uint(64-l))
					getBuffer <<= uint(l) & 63
					bitsLeft -= l
					idx := code + int(htbl.ValOffset[l])
					sym := 0
					if idx >= 0 && idx < len(htbl.Pub.HuffVal) {
						sym = int(htbl.Pub.HuffVal[idx])
					}
					r := (sym >> 4) & 15
					s = sym & 15
					if s != 0 {
						k += r
						neg := int(^int64(getBuffer) >> 63)
						v := int(getBuffer >> (uint(64-s) & 63))
						getBuffer <<= uint(s) & 15
						bitsLeft -= s
						block[naturalOrder128[k&127]&63] = domain.JCOEF(v + (neg & extendOffset[s]))
						continue
					}
					if r != 15 {
						dcOnly = k == 1
						break
					}
					k += 15
					continue
				}
				// Corrupt code (l == 17): match jdhuff.c bit consumption via huffDecode.
				state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
				state.NextInputByte, state.BytesInBuffer = data, len(data)
				sym, err := huffDecode(state, htbl, HuffLookahead+1, unreadMarker, insufficientData)
				getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
				data = state.NextInputByte[:state.BytesInBuffer]
				if err != nil {
					if err != ErrHuffBadCode {
						goto failMCU
					}
					sym = 0
				}
				r := (sym >> 4) & 15
				s = sym & 15
				if s != 0 {
					k += r
					if bitsLeft < s {
						state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
						state.NextInputByte, state.BytesInBuffer = data, len(data)
						okFill := fillBitBufferFlag(state, s, unreadMarker, insufficientData)
						getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
						data = state.NextInputByte[:state.BytesInBuffer]
						if !okFill || bitsLeft < s {
							goto failMCU
						}
					}
					neg := int(^int64(getBuffer) >> 63)
					v := int(getBuffer >> (uint(64-s) & 63))
					getBuffer <<= uint(s) & 15
					bitsLeft -= s
					block[naturalOrder128[k&127]&63] = domain.JCOEF(v + (neg & extendOffset[s]))
					continue
				}
				if r != 15 {
					dcOnly = k == 1
					break
				}
				k += 15
				continue
			}

			// Cold tail path: < 32 bits left at end of scan or right at a marker.
			state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
			state.NextInputByte, state.BytesInBuffer = data, len(data)
			sym, err := huffDecodeFast(state, htbl, unreadMarker, insufficientData)
			getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
			data = state.NextInputByte[:state.BytesInBuffer]
			if err != nil {
				if err != ErrHuffBadCode {
					goto failMCU
				}
				sym = 0
			}
			r := (sym >> 4) & 15
			s = sym & 15
			if s != 0 {
				k += r
				if bitsLeft < s {
					state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
					state.NextInputByte, state.BytesInBuffer = data, len(data)
					okFill := fillBitBufferFlag(state, s, unreadMarker, insufficientData)
					getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
					data = state.NextInputByte[:state.BytesInBuffer]
					if !okFill || bitsLeft < s {
						goto failMCU
					}
				}
				neg := int(^int64(getBuffer) >> 63)
				v := int(getBuffer >> (uint(64-s) & 63))
				getBuffer <<= uint(s) & 15
				bitsLeft -= s
				block[naturalOrder128[k&127]&63] = domain.JCOEF(v + (neg & extendOffset[s]))
			} else {
				if r != 15 {
					dcOnly = k == 1
					break
				}
				k += 15
			}
		}

		if dcOnly {
			curDCOnly |= 1 << uint(blkn)
		} else {
			curDirty |= 1 << uint(blkn)
		}
	}

	state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
	state.NextInputByte, state.BytesInBuffer = data, len(data)
	permState.GetBuffer = getBuffer
	permState.BitsLeft = bitsLeft
	*savedState = saved
	*dirtyMask = curDirty
	return curDCOnly, true

failMCU:
	curDirty |= 1 << uint(blkn)
	for b := blkn + 1; b < blocksInMCU; b++ {
		if prevDirty&(1<<uint(b)) != 0 {
			blocks[b] = domain.Block{}
		} else {
			blocks[b][0] = 0
		}
		curDCOnly |= 1 << uint(b)
	}
	*dirtyMask = curDirty
	state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
	state.NextInputByte, state.BytesInBuffer = data, len(data)
	return curDCOnly, false
}

// DecodeMCUDCFirst decodes MCU for DC initial scan in progressive mode.
// Ported from decode_mcu_DC_first in jdhuff.c.
func DecodeMCUDCFirst(
	state *BitReadWorkingState,
	permState *BitReadState,
	savedState *SavableState,
	blocks []domain.Block,
	dcTables []*DerivedHuffTable,
	blocksInMCU int,
	mcuMembership []int,
	Al int,
	restartInterval int,
	restartsToGo *int,
	insufficientData *bool,
	unreadMarker *byte,
) bool {
	if restartInterval != 0 {
		if restartsToGo == nil || *restartsToGo <= 0 {
			return false
		}
	}
	if state == nil || permState == nil || savedState == nil || insufficientData == nil || unreadMarker == nil {
		return false
	}
	if Al < 0 || Al > 13 || blocksInMCU < 0 || blocksInMCU > len(blocks) ||
		blocksInMCU > len(dcTables) || blocksInMCU > len(mcuMembership) {
		return false
	}

	if !*insufficientData {
		getBuffer := permState.GetBuffer
		bitsLeft := permState.BitsLeft
		if bitsLeft <= 0 {
			bitsLeft = 0
			getBuffer = 0
		} else if bitsLeft > BitBufSize {
			bitsLeft = BitBufSize
		}
		bytesInBuffer := state.BytesInBuffer
		if bytesInBuffer < 0 {
			bytesInBuffer = 0
		}
		if bytesInBuffer > len(state.NextInputByte) {
			bytesInBuffer = len(state.NextInputByte)
		}
		data := state.NextInputByte[:bytesInBuffer]
		saved := *savedState

		for blkn := 0; blkn < blocksInMCU; blkn++ {
			block := &blocks[blkn]
			ci := mcuMembership[blkn]
			htbl := dcTables[blkn]
			if ci < 0 || ci >= len(saved.LastDCVal) || htbl == nil || htbl.Pub == nil {
				state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
				state.NextInputByte, state.BytesInBuffer = data, len(data)
				return false
			}

			if bitsLeft < 32 {
				if *unreadMarker == 0 && len(data) >= 4 {
					v := binary.BigEndian.Uint32(data)
					if ((^v - 0x01010101) & v & 0x80808080) == 0 {
						getBuffer |= uint64(v) << (uint(32-bitsLeft) & 63)
						bitsLeft += 32
						data = data[4:]
					}
				}
				if bitsLeft < 32 && *unreadMarker == 0 && len(data) > 0 {
					state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
					state.NextInputByte, state.BytesInBuffer = data, len(data)
					_ = fillBitBufferFlag(state, 0, unreadMarker, insufficientData)
					getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
					data = state.NextInputByte[:state.BytesInBuffer]
				}
			}

			var s int
			if bitsLeft >= 32 {
				entry := htbl.lookFast[getBuffer>>(64-HuffLookahead)]
				if nb := int(entry >> 8); nb != 0 {
					getBuffer <<= uint(nb) & 63
					bitsLeft -= nb
					s = int(entry & 0xFF)
				} else {
					code16 := int32(getBuffer >> 48)
					l := HuffLookahead + 1
					for code16 > htbl.maxCodeLJ[l] {
						l++
					}
					if l <= 16 {
						code := int(getBuffer >> uint(64-l))
						getBuffer <<= uint(l) & 63
						bitsLeft -= l
						idx := code + int(htbl.ValOffset[l])
						if idx >= 0 && idx < len(htbl.Pub.HuffVal) {
							s = int(htbl.Pub.HuffVal[idx])
						}
					} else {
						state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
						state.NextInputByte, state.BytesInBuffer = data, len(data)
						sym, err := huffDecode(state, htbl, HuffLookahead+1, unreadMarker, insufficientData)
						getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
						data = state.NextInputByte[:state.BytesInBuffer]
						if err != nil {
							if err != ErrHuffBadCode {
								return false
							}
							sym = 0
						}
						s = sym
					}
				}
				if s > 15 {
					state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
					state.NextInputByte, state.BytesInBuffer = data, len(data)
					return false
				}
				if s != 0 {
					if bitsLeft < s {
						state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
						state.NextInputByte, state.BytesInBuffer = data, len(data)
						if !fillBitBufferFlag(state, s, unreadMarker, insufficientData) || state.BitsLeft < s {
							return false
						}
						getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
						data = state.NextInputByte[:state.BytesInBuffer]
					}
					neg := int(^int64(getBuffer) >> 63)
					r := int(getBuffer >> (uint(64-s) & 63))
					getBuffer <<= uint(s) & 15
					bitsLeft -= s
					s = r + (neg & extendOffset[s&15])
				}
			} else {
				state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
				state.NextInputByte, state.BytesInBuffer = data, len(data)
				sym, err := huffDecodeFast(state, htbl, unreadMarker, insufficientData)
				getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
				data = state.NextInputByte[:state.BytesInBuffer]
				if err != nil {
					if err != ErrHuffBadCode {
						return false
					}
					sym = 0
				}
				s = sym
				if s > 15 {
					return false
				}
				if s != 0 {
					if bitsLeft < s {
						state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
						state.NextInputByte, state.BytesInBuffer = data, len(data)
						if !fillBitBufferFlag(state, s, unreadMarker, insufficientData) || state.BitsLeft < s {
							return false
						}
						getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
						data = state.NextInputByte[:state.BytesInBuffer]
					}
					neg := int(^int64(getBuffer) >> 63)
					r := int(getBuffer >> (uint(64-s) & 63))
					getBuffer <<= uint(s) & 15
					bitsLeft -= s
					s = r + (neg & extendOffset[s&15])
				}
			}

			s += saved.LastDCVal[ci]
			saved.LastDCVal[ci] = s
			block[0] = domain.JCOEF(s << uint(Al))
		}

		state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
		state.NextInputByte, state.BytesInBuffer = data, len(data)
		permState.GetBuffer = getBuffer
		permState.BitsLeft = bitsLeft
		*savedState = saved
	}

	if restartInterval != 0 {
		*restartsToGo--
	}

	return true
}

// DecodeMCUACFirst decodes MCU for AC initial scan in progressive mode.
// Ported from decode_mcu_AC_first in jdhuff.c (uses lookFast + maxCodeLJ only;
// never uses sequential acFast because progressive AC has EOBRUN and Al shift).
func DecodeMCUACFirst(
	state *BitReadWorkingState,
	permState *BitReadState,
	savedState *SavableState,
	block *domain.Block,
	acTable *DerivedHuffTable,
	Ss, Se, Al int,
	restartInterval int,
	restartsToGo *int,
	insufficientData *bool,
	unreadMarker *byte,
) bool {
	if restartInterval != 0 {
		if restartsToGo == nil || *restartsToGo <= 0 {
			return false
		}
	}
	if state == nil || permState == nil || savedState == nil || insufficientData == nil || unreadMarker == nil {
		return false
	}
	if Ss <= 0 || Se < Ss || Se >= domain.DCTSize2 || Al < 0 || Al > 13 || block == nil || acTable == nil || acTable.Pub == nil {
		return false
	}

	if !*insufficientData {
		EOBRUN := savedState.EOBRUN

		if EOBRUN != 0 {
			EOBRUN--
		} else {
			getBuffer := permState.GetBuffer
			bitsLeft := permState.BitsLeft
			if bitsLeft <= 0 {
				bitsLeft = 0
				getBuffer = 0
			} else if bitsLeft > BitBufSize {
				bitsLeft = BitBufSize
			}
			bytesInBuffer := state.BytesInBuffer
			if bytesInBuffer < 0 {
				bytesInBuffer = 0
			}
			if bytesInBuffer > len(state.NextInputByte) {
				bytesInBuffer = len(state.NextInputByte)
			}
			data := state.NextInputByte[:bytesInBuffer]
			lookFast := &acTable.lookFast
			alShift := uint(Al)

			for k := Ss; k <= Se; k++ {
				if bitsLeft < 32 {
					if *unreadMarker == 0 && len(data) >= 4 {
						v := binary.BigEndian.Uint32(data)
						if ((^v - 0x01010101) & v & 0x80808080) == 0 {
							getBuffer |= uint64(v) << (uint(32-bitsLeft) & 63)
							bitsLeft += 32
							data = data[4:]
						}
					}
					if bitsLeft < 32 && *unreadMarker == 0 && len(data) > 0 {
						state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
						state.NextInputByte, state.BytesInBuffer = data, len(data)
						_ = fillBitBufferFlag(state, 0, unreadMarker, insufficientData)
						getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
						data = state.NextInputByte[:state.BytesInBuffer]
					}
				}

				var sym int
				if bitsLeft >= 32 {
					entry := lookFast[getBuffer>>(64-HuffLookahead)]
					if nb := int(entry >> 8); nb != 0 {
						getBuffer <<= uint(nb) & 63
						bitsLeft -= nb
						sym = int(entry & 0xFF)
					} else {
						code16 := int32(getBuffer >> 48)
						l := HuffLookahead + 1
						for code16 > acTable.maxCodeLJ[l] {
							l++
						}
						if l <= 16 {
							code := int(getBuffer >> uint(64-l))
							getBuffer <<= uint(l) & 63
							bitsLeft -= l
							idx := code + int(acTable.ValOffset[l])
							if idx >= 0 && idx < len(acTable.Pub.HuffVal) {
								sym = int(acTable.Pub.HuffVal[idx])
							}
						} else {
							state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
							state.NextInputByte, state.BytesInBuffer = data, len(data)
							s2, err := huffDecode(state, acTable, HuffLookahead+1, unreadMarker, insufficientData)
							getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
							data = state.NextInputByte[:state.BytesInBuffer]
							if err != nil {
								if err != ErrHuffBadCode {
									return false
								}
								s2 = 0
							}
							sym = s2
						}
					}
				} else {
					state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
					state.NextInputByte, state.BytesInBuffer = data, len(data)
					s2, err := huffDecodeFast(state, acTable, unreadMarker, insufficientData)
					getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
					data = state.NextInputByte[:state.BytesInBuffer]
					if err != nil {
						if err != ErrHuffBadCode {
							return false
						}
						s2 = 0
					}
					sym = s2
				}

				r := (sym >> 4) & 15
				s := sym & 15
				if s != 0 {
					k += r
					if bitsLeft < s {
						state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
						state.NextInputByte, state.BytesInBuffer = data, len(data)
						if !fillBitBufferFlag(state, s, unreadMarker, insufficientData) || state.BitsLeft < s {
							return false
						}
						getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
						data = state.NextInputByte[:state.BytesInBuffer]
					}
					neg := int(^int64(getBuffer) >> 63)
					v := int(getBuffer >> (uint(64-s) & 63))
					getBuffer <<= uint(s) & 15
					bitsLeft -= s
					val := v + (neg & extendOffset[s])
					if k <= Se {
						block[naturalOrder128[k&127]&63] = domain.JCOEF(val << alShift)
					} else {
						break
					}
				} else {
					if r != 15 {
						if r != 0 {
							EOBRUN = 1 << uint(r)
							if bitsLeft < r {
								state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
								state.NextInputByte, state.BytesInBuffer = data, len(data)
								if !fillBitBufferFlag(state, r, unreadMarker, insufficientData) || state.BitsLeft < r {
									return false
								}
								getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
								data = state.NextInputByte[:state.BytesInBuffer]
							}
							nbits := r
							extra := int(getBuffer >> (uint(64-nbits) & 63))
							getBuffer <<= uint(nbits) & 15
							bitsLeft -= nbits
							EOBRUN += uint(extra)
							EOBRUN--
						}
						break
					}
					k += 15
				}
			}

			state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
			state.NextInputByte, state.BytesInBuffer = data, len(data)
			permState.GetBuffer = getBuffer
			permState.BitsLeft = bitsLeft
		}

		savedState.EOBRUN = EOBRUN
	}

	if restartInterval != 0 {
		*restartsToGo--
	}

	return true
}

// DecodeMCUDCRefine decodes MCU for DC successive approximation refinement.
// Ported from decode_mcu_DC_refine in jdhuff.c.
func DecodeMCUDCRefine(
	state *BitReadWorkingState,
	permState *BitReadState,
	blocks []domain.Block,
	blocksInMCU int,
	Al int,
	restartInterval int,
	restartsToGo *int,
	unreadMarker *byte,
) bool {
	if restartInterval != 0 {
		if restartsToGo == nil || *restartsToGo <= 0 {
			return false
		}
	}
	if state == nil || permState == nil || unreadMarker == nil {
		return false
	}
	if Al < 0 || Al > 13 || blocksInMCU < 0 || blocksInMCU > len(blocks) {
		return false
	}

	getBuffer := permState.GetBuffer
	bitsLeft := permState.BitsLeft
	if bitsLeft <= 0 {
		bitsLeft = 0
		getBuffer = 0
	} else if bitsLeft > BitBufSize {
		bitsLeft = BitBufSize
	}
	bytesInBuffer := state.BytesInBuffer
	if bytesInBuffer < 0 {
		bytesInBuffer = 0
	}
	if bytesInBuffer > len(state.NextInputByte) {
		bytesInBuffer = len(state.NextInputByte)
	}
	data := state.NextInputByte[:bytesInBuffer]

	p1 := domain.JCOEF(1 << uint(Al))
	hitMarker := false

	for blkn := 0; blkn < blocksInMCU; blkn++ {
		if bitsLeft < 1 {
			if *unreadMarker == 0 && len(data) >= 4 {
				v := binary.BigEndian.Uint32(data)
				if ((^v - 0x01010101) & v & 0x80808080) == 0 {
					getBuffer |= uint64(v) << (uint(32-bitsLeft) & 63)
					bitsLeft += 32
					data = data[4:]
				}
			}
			if bitsLeft < 1 {
				state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
				state.NextInputByte, state.BytesInBuffer = data, len(data)
				if !fillBitBufferFlag(state, 1, unreadMarker, &hitMarker) || state.BitsLeft < 1 {
					return false
				}
				getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
				data = state.NextInputByte[:state.BytesInBuffer]
				if hitMarker {
					permState.GetBuffer = getBuffer
					permState.BitsLeft = bitsLeft
					return false
				}
			}
		}
		if getBuffer>>63 != 0 {
			blocks[blkn][0] |= p1
		}
		getBuffer <<= 1
		bitsLeft--
	}

	state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
	state.NextInputByte, state.BytesInBuffer = data, len(data)
	permState.GetBuffer = getBuffer
	permState.BitsLeft = bitsLeft

	if restartInterval != 0 {
		*restartsToGo--
	}

	return true
}

// DecodeMCUACRefine decodes MCU for AC successive approximation refinement.
// Ported from decode_mcu_AC_refine in jdhuff.c.
// Returns true on success. On failure, any newly nonzero coefficients are undone.
func DecodeMCUACRefine(
	state *BitReadWorkingState,
	permState *BitReadState,
	savedState *SavableState,
	block *domain.Block,
	acTable *DerivedHuffTable,
	Ss, Se, Al int,
	restartInterval int,
	restartsToGo *int,
	insufficientData *bool,
	unreadMarker *byte,
) bool {
	if restartInterval != 0 {
		if restartsToGo == nil || *restartsToGo <= 0 {
			return false
		}
	}
	if state == nil || permState == nil || savedState == nil || insufficientData == nil || unreadMarker == nil {
		return false
	}
	if Ss <= 0 || Se < Ss || Se >= domain.DCTSize2 || Al < 0 || Al > 13 || block == nil || acTable == nil || acTable.Pub == nil {
		return false
	}

	if !*insufficientData {
		p1 := domain.JCOEF(1 << uint(Al))
		m1 := domain.JCOEF(-p1)

		getBuffer := permState.GetBuffer
		bitsLeft := permState.BitsLeft
		if bitsLeft <= 0 {
			bitsLeft = 0
			getBuffer = 0
		} else if bitsLeft > BitBufSize {
			bitsLeft = BitBufSize
		}
		bytesInBuffer := state.BytesInBuffer
		if bytesInBuffer < 0 {
			bytesInBuffer = 0
		}
		if bytesInBuffer > len(state.NextInputByte) {
			bytesInBuffer = len(state.NextInputByte)
		}
		data := state.NextInputByte[:bytesInBuffer]
		lookFast := &acTable.lookFast
		EOBRUN := savedState.EOBRUN

		var numNewNZ int
		var newNZPos [domain.DCTSize2]uint8

		k := Ss
		if EOBRUN == 0 {
			for k <= Se {
				if bitsLeft < 32 {
					if *unreadMarker == 0 && len(data) >= 4 {
						v := binary.BigEndian.Uint32(data)
						if ((^v - 0x01010101) & v & 0x80808080) == 0 {
							getBuffer |= uint64(v) << (uint(32-bitsLeft) & 63)
							bitsLeft += 32
							data = data[4:]
						}
					}
					if bitsLeft < 32 && *unreadMarker == 0 && len(data) > 0 {
						state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
						state.NextInputByte, state.BytesInBuffer = data, len(data)
						_ = fillBitBufferFlag(state, 0, unreadMarker, insufficientData)
						getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
						data = state.NextInputByte[:state.BytesInBuffer]
					}
				}

				var sym int
				if bitsLeft >= 32 {
					entry := lookFast[getBuffer>>(64-HuffLookahead)]
					if nb := int(entry >> 8); nb != 0 {
						getBuffer <<= uint(nb) & 63
						bitsLeft -= nb
						sym = int(entry & 0xFF)
					} else {
						code16 := int32(getBuffer >> 48)
						l := HuffLookahead + 1
						for code16 > acTable.maxCodeLJ[l] {
							l++
						}
						if l <= 16 {
							code := int(getBuffer >> uint(64-l))
							getBuffer <<= uint(l) & 63
							bitsLeft -= l
							idx := code + int(acTable.ValOffset[l])
							if idx >= 0 && idx < len(acTable.Pub.HuffVal) {
								sym = int(acTable.Pub.HuffVal[idx])
							}
						} else {
							state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
							state.NextInputByte, state.BytesInBuffer = data, len(data)
							s2, err := huffDecode(state, acTable, HuffLookahead+1, unreadMarker, insufficientData)
							getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
							data = state.NextInputByte[:state.BytesInBuffer]
							if err != nil {
								if err != ErrHuffBadCode {
									goto undoit
								}
								s2 = 0
							}
							sym = s2
						}
					}
				} else {
					state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
					state.NextInputByte, state.BytesInBuffer = data, len(data)
					s2, err := huffDecodeFast(state, acTable, unreadMarker, insufficientData)
					getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
					data = state.NextInputByte[:state.BytesInBuffer]
					if err != nil {
						if err != ErrHuffBadCode {
							goto undoit
						}
						s2 = 0
					}
					sym = s2
				}

				r := (sym >> 4) & 15
				s := sym & 15
				if s != 0 {
					if bitsLeft < 1 {
						state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
						state.NextInputByte, state.BytesInBuffer = data, len(data)
						okFill := fillBitBufferFlag(state, 1, unreadMarker, insufficientData)
						getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
						data = state.NextInputByte[:state.BytesInBuffer]
						if !okFill || bitsLeft < 1 {
							goto undoit
						}
					}
					if getBuffer>>63 != 0 {
						s = int(p1)
					} else {
						s = int(m1)
					}
					getBuffer <<= 1
					bitsLeft--
				} else {
					if r != 15 {
						EOBRUN = 1 << uint(r)
						if r != 0 {
							if bitsLeft < r {
								state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
								state.NextInputByte, state.BytesInBuffer = data, len(data)
								okFill := fillBitBufferFlag(state, r, unreadMarker, insufficientData)
								getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
								data = state.NextInputByte[:state.BytesInBuffer]
								if !okFill || bitsLeft < r {
									goto undoit
								}
							}
							nbits := r
							extra := int(getBuffer >> (uint(64-nbits) & 63))
							getBuffer <<= uint(nbits) & 15
							bitsLeft -= nbits
							EOBRUN += uint(extra)
						}
						break
					}
				}

				// Advance over already-nonzero coefs and r still-zero coefs
				for {
					pos := naturalOrder128[k&127] & 63
					thiscoef := block[pos]
					if thiscoef != 0 {
						if bitsLeft < 1 {
							if *unreadMarker == 0 && len(data) >= 4 {
								v := binary.BigEndian.Uint32(data)
								if ((^v - 0x01010101) & v & 0x80808080) == 0 {
									getBuffer |= uint64(v) << (uint(32-bitsLeft) & 63)
									bitsLeft += 32
									data = data[4:]
								}
							}
							if bitsLeft < 1 {
								state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
								state.NextInputByte, state.BytesInBuffer = data, len(data)
								okFill := fillBitBufferFlag(state, 1, unreadMarker, insufficientData)
								getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
								data = state.NextInputByte[:state.BytesInBuffer]
								if !okFill || bitsLeft < 1 {
									goto undoit
								}
							}
						}
						if getBuffer>>63 != 0 {
							if thiscoef&p1 == 0 {
								if thiscoef >= 0 {
									block[pos] += p1
								} else {
									block[pos] += m1
								}
							}
						}
						getBuffer <<= 1
						bitsLeft--
					} else {
						r--
						if r < 0 {
							break
						}
					}
					k++
					if k > Se {
						break
					}
				}
				if s != 0 && k <= Se && numNewNZ < len(newNZPos) {
					pos := naturalOrder128[k&127] & 63
					block[pos] = domain.JCOEF(s)
					newNZPos[numNewNZ] = pos
					numNewNZ++
				}
				k++
				if k > Se {
					break
				}
			}
		}

		if EOBRUN != 0 {
			for k <= Se {
				pos := naturalOrder128[k&127] & 63
				thiscoef := block[pos]
				if thiscoef != 0 {
					if bitsLeft < 1 {
						if *unreadMarker == 0 && len(data) >= 4 {
							v := binary.BigEndian.Uint32(data)
							if ((^v - 0x01010101) & v & 0x80808080) == 0 {
								getBuffer |= uint64(v) << (uint(32-bitsLeft) & 63)
								bitsLeft += 32
								data = data[4:]
							}
						}
						if bitsLeft < 1 {
							state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
							state.NextInputByte, state.BytesInBuffer = data, len(data)
							okFill := fillBitBufferFlag(state, 1, unreadMarker, insufficientData)
							getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
							data = state.NextInputByte[:state.BytesInBuffer]
							if !okFill || bitsLeft < 1 {
								goto undoit
							}
						}
					}
					if getBuffer>>63 != 0 {
						if thiscoef&p1 == 0 {
							if thiscoef >= 0 {
								block[pos] += p1
							} else {
								block[pos] += m1
							}
						}
					}
					getBuffer <<= 1
					bitsLeft--
				}
				k++
			}
			EOBRUN--
		}

		state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
		state.NextInputByte, state.BytesInBuffer = data, len(data)
		permState.GetBuffer = getBuffer
		permState.BitsLeft = bitsLeft
		savedState.EOBRUN = EOBRUN
		goto done

	undoit:
		state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
		state.NextInputByte, state.BytesInBuffer = data, len(data)
		for numNewNZ > 0 {
			numNewNZ--
			block[newNZPos[numNewNZ]] = 0
		}
		return false
	}

done:
	if restartInterval != 0 {
		*restartsToGo--
	}

	return true
}

// InitBitReader initializes the bit reader state from a data slice.
func InitBitReader(state *BitReadWorkingState, data []byte) {
	if state == nil {
		return
	}
	state.NextInputByte = data
	state.BytesInBuffer = len(data)
	state.GetBuffer = 0
	state.BitsLeft = 0
}

// GetBits extracts n bits from the bitstream. Caller must ensure enough bits
// are available (call fillBitBuffer first if needed).
func GetBits(state *BitReadWorkingState, n int) int {
	if state == nil || n <= 0 || n > 32 || state.BitsLeft < n {
		return 0
	}
	val := int(state.GetBuffer >> uint(64-n))
	state.GetBuffer <<= uint(n) & 63
	state.BitsLeft -= n
	return val
}

// PeekBits peeks at the next n bits without consuming them.
func PeekBits(state *BitReadWorkingState, n int) int {
	if state == nil || n <= 0 || n > 32 || state.BitsLeft < n {
		return 0
	}
	return int(state.GetBuffer >> uint(64-n))
}
