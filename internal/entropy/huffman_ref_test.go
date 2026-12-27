package entropy

import "github.com/dh-kam/djpeg-go/internal/domain"

// decodeMCUSequentialRef is the straightforward port of decode_mcu from
// jdhuff.c that DecodeMCUSequential was optimized from. It is kept as the
// oracle for the differential test in huffman_diff_test.go.
func decodeMCUSequentialRef(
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
		if *restartsToGo == 0 {
			// Caller must handle restart processing
			return false
		}
	}

	// If we've run out of data, leave the MCU set to zeroes
	if !*insufficientData {
		// Load up working state
		getBuffer := permState.GetBuffer
		bitsLeft := permState.BitsLeft
		state.GetBuffer = getBuffer
		state.BitsLeft = bitsLeft

		saved := *savedState // copy

		for blkn := 0; blkn < blocksInMCU; blkn++ {
			block := &blocks[blkn]
			htbl := dcTables[blkn]

			// Section F.2.2.1: decode the DC coefficient difference
			s, err := huffDecodeFast(state, htbl, unreadMarker, insufficientData)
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

			ci := mcuMembership[blkn]
			s += saved.LastDCVal[ci]
			saved.LastDCVal[ci] = s
			block[0] = domain.JCOEF(s)

			// Section F.2.2.2: decode the AC coefficients
			htbl = acTables[blkn]
			for k := 1; k < domain.DCTSize2; k++ {
				s, err = huffDecodeFast(state, htbl, unreadMarker, insufficientData)
				if err != nil {
					if err != ErrHuffBadCode {
						return false
					}
					s = 0
				}

				r = s >> 4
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
					s = HuffExtend(r, s)
					// Output coefficient in natural order.
					// Extra entries in domain.NaturalOrder save us if k >= domain.DCTSize2.
					block[domain.NaturalOrder[k]] = domain.JCOEF(s)
				} else {
					if r != 15 {
						break // End of block
					}
					k += 15 // ZRL: skip 15 zeroes
				}
			}
		}

		// Completed MCU, update state
		permState.GetBuffer = state.GetBuffer
		permState.BitsLeft = state.BitsLeft
		*savedState = saved
	}

	// Account for restart interval
	if restartInterval != 0 {
		*restartsToGo--
	}

	return true
}
