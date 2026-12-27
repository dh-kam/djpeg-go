package entropy

import (
	"encoding/binary"
	"errors"
	"github.com/dh-kam/djpeg-go/internal/domain"
)

// Errors returned by the Huffman decoder.
var (
	ErrBadHuffTable = errors.New("jpeg: bad Huffman table")
	ErrHitMarker    = errors.New("jpeg: hit marker in compressed data")
	ErrHuffBadCode  = errors.New("jpeg: bad Huffman code")
	ErrSuspension   = errors.New("jpeg: data source suspension")
)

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
	dtbl := new(DerivedHuffTable)
	dtbl.Pub = htbl

	// Figure C.1: make table of Huffman code length for each symbol.
	huffSize := make([]int, 0, 257)
	p := 0
	for l := 1; l <= 16; l++ {
		i := int(htbl.Bits[l])
		if i < 0 || p+i > 256 {
			return nil, ErrBadHuffTable
		}
		for j := 0; j < i; j++ {
			huffSize = append(huffSize, l)
		}
		p += i
	}
	if isDC {
		for i := 0; i < p; i++ {
			if htbl.HuffVal[i] > 15 {
				return nil, ErrBadHuffTable
			}
		}
	}

	// Figure C.2: generate the codes themselves.
	// We also validate that the counts represent a legal Huffman code tree.
	huffCode := make([]uint, 257)
	code := uint(0)
	si := 0
	if len(huffSize) > 0 {
		si = huffSize[0]
	}
	p = 0
	for p < len(huffSize) {
		for p < len(huffSize) && huffSize[p] == si {
			huffCode[p] = code
			code++
			p++
		}
		// code is now 1 more than the last code used for codelength si;
		// but it must still fit in si bits.
		if int64(code) >= (int64(1) << uint(si)) {
			return nil, ErrBadHuffTable
		}
		code <<= 1
		si++
	}

	// Figure F.15: generate decoding tables for bit-sequential decoding.
	p = 0
	for l := 1; l <= 16; l++ {
		if htbl.Bits[l] != 0 {
			// valoffset[l] = huffval[] index of 1st symbol of code length l,
			// minus the minimum code of length l
			dtbl.ValOffset[l] = int32(p) - int32(huffCode[p])
			p += int(htbl.Bits[l])
			dtbl.MaxCode[l] = int32(huffCode[p-1])
		} else {
			dtbl.MaxCode[l] = -1
		}
	}
	dtbl.MaxCode[17] = 0xFFFFF // sentinel ensures huffDecode terminates

	// Compute lookahead tables to speed up decoding.
	// First set all entries to 0, indicating "too long";
	// then iterate through short codes and fill in entries.
	for i := range dtbl.LookNBits {
		dtbl.LookNBits[i] = 0
		dtbl.lookFast[i] = 0
	}

	p = 0
	for l := 1; l <= HuffLookahead; l++ {
		for i := 0; i < int(htbl.Bits[l]); i++ {
			// l = current code length, p = its index in huffCode & HuffVal.
			// Generate left-justified code followed by all possible bit sequences.
			lookBits := int(huffCode[p]) << (HuffLookahead - l)
			sym := htbl.HuffVal[p]
			packed := uint16(l)<<8 | uint16(sym)
			for ctr := 1 << (HuffLookahead - l); ctr > 0; ctr-- {
				dtbl.LookNBits[lookBits] = l
				dtbl.LookSym[lookBits] = sym
				dtbl.lookFast[lookBits] = packed
				lookBits++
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
	const minGetBits = BitBufSize - 7 // 25 for 32-bit buffer

	getBuffer := state.GetBuffer
	bitsLeft := state.BitsLeft
	if bitsLeft < 0 {
		bitsLeft = 0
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
		// Fast multi-byte refill when enough bytes remain and none is 0xFF.
		// Reads the exact same number of bytes (1..4) as the byte loop below so
		// bit-buffer and stream state stay bit-for-bit identical.
		if bitsLeft >= 0 && bitsLeft < minGetBits && bytesInBuffer >= 4 && len(data) >= 4 {
			switch {
			case bitsLeft == 0:
				v := binary.BigEndian.Uint32(data)
				if ((^v - 0x01010101) & v & 0x80808080) == 0 {
					state.GetBuffer = v
					state.BitsLeft = 32
					state.NextInputByte = data[4:]
					state.BytesInBuffer = bytesInBuffer - 4
					return true
				}
			case bitsLeft <= 8:
				v3 := binary.BigEndian.Uint32(data) >> 8
				if ((^v3 - 0x00010101) & v3 & 0x00808080) == 0 {
					state.GetBuffer = (getBuffer << 24) | v3
					state.BitsLeft = bitsLeft + 24
					state.NextInputByte = data[3:]
					state.BytesInBuffer = bytesInBuffer - 3
					return true
				}
			case bitsLeft <= 16:
				v2 := uint32(binary.BigEndian.Uint16(data))
				if ((^v2 - 0x00000101) & v2 & 0x00008080) == 0 {
					state.GetBuffer = (getBuffer << 16) | v2
					state.BitsLeft = bitsLeft + 16
					state.NextInputByte = data[2:]
					state.BytesInBuffer = bytesInBuffer - 2
					return true
				}
			default: // 17 <= bitsLeft <= 24
				b0 := data[0]
				if b0 != 0xFF {
					state.GetBuffer = (getBuffer << 8) | uint32(b0)
					state.BitsLeft = bitsLeft + 8
					state.NextInputByte = data[1:]
					state.BytesInBuffer = bytesInBuffer - 1
					return true
				}
			}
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

			getBuffer = (getBuffer << 8) | uint32(c)
			bitsLeft += 8
		}
	}

	if *unreadMarker != 0 && nbits > bitsLeft {
		if insufficientData != nil {
			*insufficientData = true
		}
		if bitsLeft < minGetBits {
			getBuffer <<= uint(minGetBits - bitsLeft)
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

// huffExtendBranchless is HuffExtend without a data-dependent branch; the
// sign of an AC coefficient is close to random, so the branch mispredicts about
// half the time. It requires 1 <= s <= 15, which holds for AC symbols (the
// size nibble), so (1<<s) and the subtraction cannot overflow.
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
	if state.BitsLeft < 0 {
		state.BitsLeft = 0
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

	// Fetch minBits bits
	getBuffer := state.GetBuffer
	bitsLeft := state.BitsLeft
	code := int((getBuffer >> uint(bitsLeft-l)) & uint32((1<<uint(l))-1))
	bitsLeft -= l

	// Collect the rest of the Huffman code one bit at a time (Figure F.16).
	for l <= 16 && code > int(htbl.MaxCode[l]) {
		code <<= 1
		if bitsLeft < 1 {
			// Must sync state with our local variables before calling
			// fillBitBuffer, because fillBitBuffer reads state.GetBuffer
			// and state.BitsLeft to know what's already buffered.
			state.GetBuffer = getBuffer
			state.BitsLeft = bitsLeft
			if !fillBitBufferFlag(state, 1, unreadMarker, insufficientData) || state.BitsLeft < 1 {
				return -1, ErrSuspension
			}
			getBuffer = state.GetBuffer
			bitsLeft = state.BitsLeft
		}
		code |= int((getBuffer >> uint(bitsLeft-1)) & 1)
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
// the derived table. This is the hot path.
//
// Returns (symbol, error). On suspension or marker, returns error.
// The state is updated in-place.
func HuffDecodeFast(state *BitReadWorkingState, htbl *DerivedHuffTable, unreadMarker *byte) (int, error) {
	return huffDecodeFast(state, htbl, unreadMarker, nil)
}

func huffDecodeFast(state *BitReadWorkingState, htbl *DerivedHuffTable, unreadMarker *byte, insufficientData *bool) (int, error) {
	if state == nil || htbl == nil || htbl.Pub == nil || unreadMarker == nil {
		return -1, ErrSuspension
	}
	if state.BitsLeft < 0 {
		state.BitsLeft = 0
	}
	getBuffer := state.GetBuffer
	bitsLeft := state.BitsLeft

	// Try the fast path with lookahead
	if bitsLeft < HuffLookahead {
		if !fillBitBufferFlag(state, 0, unreadMarker, insufficientData) {
			return -1, ErrSuspension
		}
		getBuffer = state.GetBuffer
		bitsLeft = state.BitsLeft
		if bitsLeft < HuffLookahead {
			// Slow path
			return huffDecode(state, htbl, 1, unreadMarker, insufficientData)
		}
	}

	// Peek at the next HuffLookahead bits
	look := int((getBuffer >> uint(bitsLeft-HuffLookahead)) & 0xFF)
	nb := htbl.LookNBits[look]
	if nb != 0 {
		// Fast path: code is nb bits long
		state.BitsLeft = bitsLeft - nb
		return int(htbl.LookSym[look]), nil
	}
	// Slow path: code is longer than HuffLookahead
	state.GetBuffer = getBuffer
	state.BitsLeft = bitsLeft
	return huffDecode(state, htbl, HuffLookahead+1, unreadMarker, insufficientData)
}

// decodeMCUSequential decodes one MCU's worth of Huffman-compressed
// coefficients for sequential (non-progressive) JPEG, full-size blocks.
// Ported from decode_mcu in jdhuff.c.
//
// Parameters:
//   - state: bit reading state (updated in-place)
//   - permState: persistent bit state to save/restore
//   - savedState: savable state (DC values, updated in-place)
//   - blocks: output blocks (must be pre-zeroed)
//   - dcTables: DC Huffman tables for each block in MCU
//   - acTables: AC Huffman tables for each block in MCU
//   - blocksInMCU: number of blocks in this MCU
//   - mcuMembership: component index for each block
//   - restartInterval: restart interval (0 if none)
//   - restartsToGo: remaining MCUs in restart interval (updated in-place)
//   - insufficientData: set to true if we hit a marker prematurely
//   - unreadMarker: nonzero if we hit a marker
//   - readRestartFn: function to handle restart markers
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
	// Process restart marker if needed
	if restartInterval != 0 {
		if restartsToGo == nil || *restartsToGo <= 0 {
			// Caller must handle restart processing
			return false
		}
	}
	if state == nil || permState == nil || savedState == nil || insufficientData == nil || unreadMarker == nil {
		return false
	}
	if blocksInMCU < 0 || blocksInMCU > len(blocks) || blocksInMCU > len(dcTables) ||
		blocksInMCU > len(acTables) || blocksInMCU > len(mcuMembership) {
		return false
	}

	// If we've run out of data, leave the MCU set to zeroes
	if !*insufficientData {
		// The bit buffer and input cursor live in locals for the whole MCU;
		// they are written back to state only around slow paths and on exit.
		getBuffer := permState.GetBuffer
		bitsLeft := permState.BitsLeft
		data := state.NextInputByte
		bytesInBuffer := state.BytesInBuffer
		if bytesInBuffer < 0 {
			bytesInBuffer = 0
		}
		if bytesInBuffer > len(data) {
			bytesInBuffer = len(data)
		}
		if bitsLeft < 0 {
			bitsLeft = 0
		}
		state.GetBuffer = getBuffer
		state.BitsLeft = bitsLeft
		state.BytesInBuffer = bytesInBuffer

		saved := *savedState // copy
		naturalOrder := domain.NaturalOrder
		_ = naturalOrder[domain.DCTSize2+15]

		for blkn := 0; blkn < blocksInMCU; blkn++ {
			block := &blocks[blkn]
			htbl := dcTables[blkn]
			if htbl == nil || htbl.Pub == nil {
				state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
				state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
				return false
			}

			// Section F.2.2.1: decode the DC coefficient difference
			if bitsLeft < HuffLookahead && *unreadMarker == 0 && bytesInBuffer >= 4 {
				if bitsLeft == 0 {
					v := binary.BigEndian.Uint32(data)
					if ((^v - 0x01010101) & v & 0x80808080) == 0 {
						getBuffer = v
						bitsLeft = 32
						data = data[4:]
						bytesInBuffer -= 4
					}
				} else {
					v3 := binary.BigEndian.Uint32(data) >> 8
					if ((^v3 - 0x00010101) & v3 & 0x00808080) == 0 {
						getBuffer = (getBuffer << 24) | v3
						bitsLeft += 24
						data = data[3:]
						bytesInBuffer -= 3
					}
				}
			}
			var s int
			if bitsLeft >= HuffLookahead {
				entry := htbl.lookFast[(getBuffer>>uint(bitsLeft-HuffLookahead))&0xFF]
				if nb := int(entry >> 8); nb != 0 {
					bitsLeft -= nb
					s = int(entry & 0xFF)
				} else {
					state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
					state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
					sym, err := huffDecode(state, htbl, HuffLookahead+1, unreadMarker, insufficientData)
					if err != nil {
						if err != ErrHuffBadCode {
							return false
						}
						sym = 0
					}
					getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
					data, bytesInBuffer = state.NextInputByte, state.BytesInBuffer
					s = sym
				}
			} else {
				state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
				state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
				sym, err := huffDecodeFast(state, htbl, unreadMarker, insufficientData)
				if err != nil {
					if err != ErrHuffBadCode {
						return false
					}
					sym = 0
				}
				getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
				data, bytesInBuffer = state.NextInputByte, state.BytesInBuffer
				s = sym
			}

			var r int
			if s > 15 {
				state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
				state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
				return false
			}
			if s != 0 {
				if bitsLeft < s {
					if *unreadMarker == 0 && bytesInBuffer >= 4 {
						switch {
						case bitsLeft == 0:
							v := binary.BigEndian.Uint32(data)
							if ((^v - 0x01010101) & v & 0x80808080) == 0 {
								getBuffer = v
								bitsLeft = 32
								data = data[4:]
								bytesInBuffer -= 4
							}
						case bitsLeft <= 8:
							v3 := binary.BigEndian.Uint32(data) >> 8
							if ((^v3 - 0x00010101) & v3 & 0x00808080) == 0 {
								getBuffer = (getBuffer << 24) | v3
								bitsLeft += 24
								data = data[3:]
								bytesInBuffer -= 3
							}
						default: // 9 <= bitsLeft <= 14
							v2 := uint32(binary.BigEndian.Uint16(data))
							if ((^v2 - 0x00000101) & v2 & 0x00008080) == 0 {
								getBuffer = (getBuffer << 16) | v2
								bitsLeft += 16
								data = data[2:]
								bytesInBuffer -= 2
							}
						}
					}
					if bitsLeft < s {
						state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
						state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
						if !fillBitBufferFlag(state, s, unreadMarker, insufficientData) || state.BitsLeft < s {
							return false
						}
						getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
						data, bytesInBuffer = state.NextInputByte, state.BytesInBuffer
					}
				}
				r = int((getBuffer >> uint(bitsLeft-s)) & uint32((1<<uint(s))-1))
				bitsLeft -= s
				s = huffExtendBranchless(r, s)
			}

			ci := mcuMembership[blkn]
			if ci < 0 || ci >= len(saved.LastDCVal) {
				state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
				state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
				return false
			}
			s += saved.LastDCVal[ci]
			saved.LastDCVal[ci] = s
			block[0] = domain.JCOEF(s)

			// Section F.2.2.2: decode the AC coefficients
			htbl = acTables[blkn]
			if htbl == nil || htbl.Pub == nil {
				state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
				state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
				return false
			}
			acLook := &htbl.lookFast
			for k := 1; k < domain.DCTSize2; k++ {
				if bitsLeft < HuffLookahead && *unreadMarker == 0 && bytesInBuffer >= 4 {
					if bitsLeft == 0 {
						v := binary.BigEndian.Uint32(data)
						if ((^v - 0x01010101) & v & 0x80808080) == 0 {
							getBuffer = v
							bitsLeft = 32
							data = data[4:]
							bytesInBuffer -= 4
						}
					} else {
						v3 := binary.BigEndian.Uint32(data) >> 8
						if ((^v3 - 0x00010101) & v3 & 0x00808080) == 0 {
							getBuffer = (getBuffer << 24) | v3
							bitsLeft += 24
							data = data[3:]
							bytesInBuffer -= 3
						}
					}
				}
				if bitsLeft >= HuffLookahead {
					entry := acLook[(getBuffer>>uint(bitsLeft-HuffLookahead))&0xFF]
					if nb := int(entry >> 8); nb != 0 {
						bitsLeft -= nb
						s = int(entry & 0xFF)
					} else {
						state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
						state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
						sym, err := huffDecode(state, htbl, HuffLookahead+1, unreadMarker, insufficientData)
						if err != nil {
							if err != ErrHuffBadCode {
								return false
							}
							sym = 0
						}
						getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
						data, bytesInBuffer = state.NextInputByte, state.BytesInBuffer
						s = sym
					}
				} else {
					state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
					state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
					sym, err := huffDecodeFast(state, htbl, unreadMarker, insufficientData)
					if err != nil {
						if err != ErrHuffBadCode {
							return false
						}
						sym = 0
					}
					getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
					data, bytesInBuffer = state.NextInputByte, state.BytesInBuffer
					s = sym
				}

				r = s >> 4
				s &= 15

				if s != 0 {
					k += r
					if bitsLeft < s {
						if *unreadMarker == 0 && bytesInBuffer >= 4 {
							switch {
							case bitsLeft == 0:
								v := binary.BigEndian.Uint32(data)
								if ((^v - 0x01010101) & v & 0x80808080) == 0 {
									getBuffer = v
									bitsLeft = 32
									data = data[4:]
									bytesInBuffer -= 4
								}
							case bitsLeft <= 8:
								v3 := binary.BigEndian.Uint32(data) >> 8
								if ((^v3 - 0x00010101) & v3 & 0x00808080) == 0 {
									getBuffer = (getBuffer << 24) | v3
									bitsLeft += 24
									data = data[3:]
									bytesInBuffer -= 3
								}
							default: // 9 <= bitsLeft <= 14
								v2 := uint32(binary.BigEndian.Uint16(data))
								if ((^v2 - 0x00000101) & v2 & 0x00008080) == 0 {
									getBuffer = (getBuffer << 16) | v2
									bitsLeft += 16
									data = data[2:]
									bytesInBuffer -= 2
								}
							}
						}
						if bitsLeft < s {
							state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
							state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
							if !fillBitBufferFlag(state, s, unreadMarker, insufficientData) || state.BitsLeft < s {
								return false
							}
							getBuffer, bitsLeft = state.GetBuffer, state.BitsLeft
							data, bytesInBuffer = state.NextInputByte, state.BytesInBuffer
						}
					}
					r = int((getBuffer >> uint(bitsLeft-s)) & uint32((1<<uint(s))-1))
					bitsLeft -= s
					s = huffExtendBranchless(r, s)
					// Output coefficient in natural order.
					// Extra entries in domain.NaturalOrder save us if k >= domain.DCTSize2.
					block[naturalOrder[k]] = domain.JCOEF(s)
				} else {
					if r != 15 {
						break // End of block
					}
					k += 15 // ZRL: skip 15 zeroes
				}
			}
		}

		// Completed MCU, update state
		state.GetBuffer, state.BitsLeft = getBuffer, bitsLeft
		state.NextInputByte, state.BytesInBuffer = data, bytesInBuffer
		permState.GetBuffer = getBuffer
		permState.BitsLeft = bitsLeft
		*savedState = saved
	}

	// Account for restart interval
	if restartInterval != 0 {
		*restartsToGo--
	}

	return true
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
		if bitsLeft < 0 {
			bitsLeft = 0
		}
		state.GetBuffer = getBuffer
		state.BitsLeft = bitsLeft
		saved := *savedState

		for blkn := 0; blkn < blocksInMCU; blkn++ {
			block := &blocks[blkn]
			ci := mcuMembership[blkn]
			if ci < 0 || ci >= len(saved.LastDCVal) || dcTables[blkn] == nil || dcTables[blkn].Pub == nil {
				return false
			}

			s, err := huffDecodeFast(state, dcTables[blkn], unreadMarker, insufficientData)
			if err != nil {
				if err != ErrHuffBadCode {
					return false
				}
				s = 0
			}

			var r int
			if s > 15 {
				return false
			}
			if s != 0 {
				if state.BitsLeft < s {
					if !fillBitBufferFlag(state, s, unreadMarker, insufficientData) || state.BitsLeft < s {
						return false
					}
				}
				getBuffer = state.GetBuffer
				bitsLeft = state.BitsLeft
				r = int((getBuffer >> uint(bitsLeft-s)) & uint32((1<<uint(s))-1))
				bitsLeft -= s
				state.GetBuffer = getBuffer
				state.BitsLeft = bitsLeft
				s = HuffExtend(r, s)
			}

			s += saved.LastDCVal[ci]
			saved.LastDCVal[ci] = s
			block[0] = domain.JCOEF(s << uint(Al))
		}

		permState.GetBuffer = state.GetBuffer
		permState.BitsLeft = state.BitsLeft
		*savedState = saved
	}

	if restartInterval != 0 {
		*restartsToGo--
	}

	return true
}

// DecodeMCUACFirst decodes MCU for AC initial scan in progressive mode.
// Ported from decode_mcu_AC_first in jdhuff.c.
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
			if bitsLeft < 0 {
				bitsLeft = 0
			}
			state.GetBuffer = getBuffer
			state.BitsLeft = bitsLeft

			for k := Ss; k <= Se; k++ {
				s, err := huffDecodeFast(state, acTable, unreadMarker, insufficientData)
				if err != nil {
					if err != ErrHuffBadCode {
						return false
					}
					s = 0
				}
				r := s >> 4
				s &= 15
				if s != 0 {
					k += r
					if state.BitsLeft < s {
						if !fillBitBufferFlag(state, s, unreadMarker, insufficientData) || state.BitsLeft < s {
							return false
						}
					}
					getBuffer = state.GetBuffer
					bitsLeft = state.BitsLeft
					r = int((getBuffer >> uint(bitsLeft-s)) & uint32((1<<uint(s))-1))
					bitsLeft -= s
					state.GetBuffer = getBuffer
					state.BitsLeft = bitsLeft
					s = huffExtendBranchless(r, s)
					if k <= Se {
						block[domain.NaturalOrder[k]] = domain.JCOEF(s << uint(Al))
					} else {
						break
					}
				} else {
					if r != 15 {
						// EOBr
						if r != 0 {
							EOBRUN = 1 << uint(r)
							if state.BitsLeft < r {
								if !fillBitBufferFlag(state, r, unreadMarker, insufficientData) || state.BitsLeft < r {
									return false
								}
							}
							getBuffer = state.GetBuffer
							bitsLeft = state.BitsLeft
							nbits := r // bit count; r is reused for the extracted value
							r = int((getBuffer >> uint(bitsLeft-nbits)) & uint32((1<<uint(nbits))-1))
							bitsLeft -= nbits
							state.GetBuffer = getBuffer
							state.BitsLeft = bitsLeft
							EOBRUN += uint(r)
							EOBRUN--
						}
						break
					}
					k += 15
				}
			}

			permState.GetBuffer = state.GetBuffer
			permState.BitsLeft = state.BitsLeft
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
	if bitsLeft < 0 {
		bitsLeft = 0
	}
	state.GetBuffer = getBuffer
	state.BitsLeft = bitsLeft

	p1 := domain.JCOEF(1 << uint(Al))
	hitMarker := false

	for blkn := 0; blkn < blocksInMCU; blkn++ {
		if state.BitsLeft < 1 {
			if !fillBitBufferFlag(state, 1, unreadMarker, &hitMarker) || state.BitsLeft < 1 {
				return false
			}
			if hitMarker {
				// Zero-stuffed bits leave remaining DC coefficients unchanged;
				// return false so caller latches insufficient_data.
				permState.GetBuffer = state.GetBuffer
				permState.BitsLeft = state.BitsLeft
				return false
			}
		}
		getBuffer = state.GetBuffer
		bitsLeft = state.BitsLeft
		if (getBuffer>>uint(bitsLeft-1))&1 != 0 {
			blocks[blkn][0] |= p1
		}
		bitsLeft--
		state.GetBuffer = getBuffer
		state.BitsLeft = bitsLeft
	}

	permState.GetBuffer = state.GetBuffer
	permState.BitsLeft = state.BitsLeft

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

		state.GetBuffer = permState.GetBuffer
		bitsLeftInit := permState.BitsLeft
		if bitsLeftInit < 0 {
			bitsLeftInit = 0
		}
		state.BitsLeft = bitsLeftInit
		EOBRUN := savedState.EOBRUN

		var numNewNZ int
		var newNZPos [domain.DCTSize2]int

		// Use a closure to implement the undo-on-failure pattern
		// (replacing the C goto undoit pattern).
		ok := func() bool {
			k := Ss

			if EOBRUN == 0 {
				for k <= Se {
					s, err := huffDecodeFast(state, acTable, unreadMarker, insufficientData)
					if err != nil {
						if err != ErrHuffBadCode {
							return false
						}
						s = 0
					}
					r := s >> 4
					s &= 15
					if s != 0 {
						if s != 1 {
							// size should always be 1 for refinement
						}
						if state.BitsLeft < 1 {
							if !fillBitBufferFlag(state, 1, unreadMarker, insufficientData) || state.BitsLeft < 1 {
								return false
							}
						}
						getBuffer := state.GetBuffer
						bitsLeft := state.BitsLeft
						if (getBuffer>>uint(bitsLeft-1))&1 != 0 {
							s = int(p1)
						} else {
							s = int(m1)
						}
						bitsLeft--
						state.GetBuffer = getBuffer
						state.BitsLeft = bitsLeft
					} else {
						if r != 15 {
							EOBRUN = 1 << uint(r)
							if r != 0 {
								if state.BitsLeft < r {
									if !fillBitBufferFlag(state, r, unreadMarker, insufficientData) || state.BitsLeft < r {
										return false
									}
								}
								getBuffer := state.GetBuffer
								bitsLeft := state.BitsLeft
								nbits := r // bit count; r is reused for the extracted value
								r = int((getBuffer >> uint(bitsLeft-nbits)) & uint32((1<<uint(nbits))-1))
								bitsLeft -= nbits
								state.GetBuffer = getBuffer
								state.BitsLeft = bitsLeft
								EOBRUN += uint(r)
							}
							break
						}
					}

					// Advance over already-nonzero coefs and r still-zero coefs
					for {
						thiscoef := block[domain.NaturalOrder[k]]
						if thiscoef != 0 {
							if state.BitsLeft < 1 {
								if !fillBitBufferFlag(state, 1, unreadMarker, insufficientData) || state.BitsLeft < 1 {
									return false
								}
							}
							getBuffer := state.GetBuffer
							bitsLeft := state.BitsLeft
							if (getBuffer>>uint(bitsLeft-1))&1 != 0 {
								if thiscoef&p1 == 0 {
									if thiscoef >= 0 {
										block[domain.NaturalOrder[k]] += p1
									} else {
										block[domain.NaturalOrder[k]] += m1
									}
								}
							}
							bitsLeft--
							state.GetBuffer = getBuffer
							state.BitsLeft = bitsLeft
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
						pos := domain.NaturalOrder[k]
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
					thiscoef := block[domain.NaturalOrder[k]]
					if thiscoef != 0 {
						if state.BitsLeft < 1 {
							if !fillBitBufferFlag(state, 1, unreadMarker, insufficientData) || state.BitsLeft < 1 {
								return false
							}
						}
						getBuffer := state.GetBuffer
						bitsLeft := state.BitsLeft
						if (getBuffer>>uint(bitsLeft-1))&1 != 0 {
							if thiscoef&p1 == 0 {
								if thiscoef >= 0 {
									block[domain.NaturalOrder[k]] += p1
								} else {
									block[domain.NaturalOrder[k]] += m1
								}
							}
						}
						bitsLeft--
						state.GetBuffer = getBuffer
						state.BitsLeft = bitsLeft
					}
					k++
				}
				EOBRUN--
			}

			return true
		}()

		if !ok {
			// Re-zero any output coefficients that we made newly nonzero
			for numNewNZ > 0 {
				numNewNZ--
				block[newNZPos[numNewNZ]] = 0
			}
			return false
		}

		permState.GetBuffer = state.GetBuffer
		permState.BitsLeft = state.BitsLeft
		savedState.EOBRUN = EOBRUN
	}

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
	getBuffer := state.GetBuffer
	bitsLeft := state.BitsLeft
	var mask uint32
	if n == 32 {
		mask = ^uint32(0)
	} else {
		mask = uint32((1 << uint(n)) - 1)
	}
	val := int((getBuffer >> uint(bitsLeft-n)) & mask)
	bitsLeft -= n
	state.GetBuffer = getBuffer
	state.BitsLeft = bitsLeft
	return val
}

// PeekBits peeks at the next n bits without consuming them.
func PeekBits(state *BitReadWorkingState, n int) int {
	if state == nil || n <= 0 || n > 32 || state.BitsLeft < n {
		return 0
	}
	var mask uint32
	if n == 32 {
		mask = ^uint32(0)
	} else {
		mask = uint32((1 << uint(n)) - 1)
	}
	return int((state.GetBuffer >> uint(state.BitsLeft-n)) & mask)
}
