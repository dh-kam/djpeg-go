package entropy

import (
	"errors"
	"github.com/dh-kam/djpeg-go/internal/domain"
)

// Arithmetic decoding errors.
var (
	ErrArithBadCode     = errors.New("jpeg: bad arithmetic code")
	ErrArithCantSuspend = errors.New("jpeg: arithmetic decoder cannot suspend")
	ErrNoArithTable     = errors.New("jpeg: no arithmetic table")
)

// DC and AC statistics bin counts.
const (
	DCStatBins = 64
	ACStatBins = 256
)

// ArithDecoder provides arithmetic entropy decoding for JPEG.
// Ported from jdarith.c + jaricom.c.
type ArithDecoder struct {
	State ArithEntropyState
}

// NewArithDecoder creates a new arithmetic decoder.
func NewArithDecoder() *ArithDecoder {
	d := &ArithDecoder{}
	// Initialize index for fixed probability estimation
	d.State.FixedBin[0] = 113
	// Mark tables unallocated
	for i := 0; i < domain.NumArithTbls; i++ {
		d.State.DCStats[i] = nil
		d.State.ACStats[i] = nil
	}
	return d
}

// InitPass initializes the arithmetic decoder for a scan.
func (d *ArithDecoder) InitPass(progressiveMode bool, compsInScan int,
	compInfos []ArithComponent, limSe int,
	Ss, Se, Ah, Al int) {
	if d == nil {
		return
	}

	entropy := &d.State
	entropy.FixedBin[0] = 113

	// Allocate and initialize statistics areas for each component
	for ci := 0; ci < compsInScan && ci < len(compInfos) && ci < domain.MaxCompsInScan; ci++ {
		compptr := compInfos[ci]

		if !progressiveMode || (Ss == 0 && Ah == 0) {
			tbl := compptr.DCTblNo
			if tbl >= 0 && tbl < domain.NumArithTbls {
				if entropy.DCStats[tbl] == nil {
					entropy.DCStats[tbl] = make([]byte, DCStatBins)
				} else {
					clear(entropy.DCStats[tbl])
				}
			}
			entropy.LastDCVal[ci] = 0
			entropy.DCContext[ci] = 0
		}
		if (!progressiveMode && limSe != 0) || (progressiveMode && Ss != 0) {
			tbl := compptr.ACTblNo
			if tbl >= 0 && tbl < domain.NumArithTbls {
				if entropy.ACStats[tbl] == nil {
					entropy.ACStats[tbl] = make([]byte, ACStatBins)
				} else {
					clear(entropy.ACStats[tbl])
				}
			}
		}
	}

	// Initialize arithmetic decoding variables
	entropy.C = 0
	entropy.A = 0
	entropy.Ct = -16 // force reading 2 initial bytes to fill C
}

// arithDecode performs the core arithmetic decoding routine.
// Returns 0 or 1 (binary decision).
// Ported from arith_decode in jdarith.c.
func (d *ArithDecoder) arithDecode(st []byte, src func() byte, unreadMarker *byte) int {
	if d == nil || len(st) == 0 || src == nil || unreadMarker == nil {
		return 0
	}
	e := &d.State
	if e.Ct == -1 {
		return 0
	}

	// Renormalization & data input per section D.2.6
	for e.A < 0x8000 {
		if e.A <= 0 && e.Ct >= 0 {
			// Invalid uninitialized or corrupted state: prevent infinite renormalization spin.
			e.Ct = -1
			return 0
		}
		e.Ct--
		if e.Ct < 0 {
			// Need to fetch next data byte
			var data byte
			if *unreadMarker != 0 {
				data = 0 // stuff zero data
			} else {
				data = src()
				if data == 0xFF {
					for fill := 0; fill < 1<<20; fill++ {
						data = src()
						if data != 0xFF {
							break
						}
					}
					if data == 0xFF {
						*unreadMarker = 0xD9
						data = 0
					} else if data == 0 {
						if *unreadMarker != 0 {
							data = 0
						} else {
							data = 0xFF
						}
					} else {
						*unreadMarker = data
						data = 0
					}
				}
			}
			e.C = (e.C << 8) | int32(data)
			e.Ct += 8
			if e.Ct < 0 {
				// Need more initial bytes
				e.Ct++
				if e.Ct == 0 {
					// Got 2 initial bytes -> re-init A and exit loop
					e.A = 0x8000
				}
			} else if e.A <= 0 {
				// Ct stepped from negative non-multiple-of-8 to >= 0 without hitting 0.
				e.Ct = -1
				return 0
			}
		}
		e.A <<= 1
	}

	// Fetch values from compact representation of Table D.3
	sv := int(st[0])
	idx := sv & 0x7F
	if idx >= len(arithTab) {
		idx = 0
	}
	qe := arithTab[idx]
	nl := byte(qe & 0xFF)
	qe >>= 8
	nm := byte(qe & 0xFF)
	qe >>= 8

	// Decode & estimation procedures per sections D.2.4 & D.2.5
	temp := e.A - qe
	e.A = temp
	temp <<= uint(e.Ct)
	if e.C >= temp {
		e.C -= temp
		// Conditional LPS exchange
		if e.A < qe {
			e.A = qe
			st[0] = byte(sv&0x80) ^ nm
		} else {
			e.A = qe
			st[0] = byte(sv&0x80) ^ nl
			sv ^= 0x80
		}
	} else if e.A < 0x8000 {
		// Conditional MPS exchange
		if e.A < qe {
			st[0] = byte(sv&0x80) ^ nl
			sv ^= 0x80
		} else {
			st[0] = byte(sv&0x80) ^ nm
		}
	}

	return sv >> 7
}

// DecodeMCUSequential decodes one MCU's worth of arithmetic-compressed
// coefficients for sequential JPEG.
// Ported from decode_mcu in jdarith.c.
//
// The src function is called to get the next byte from the data stream.
func (d *ArithDecoder) DecodeMCUSequential(
	blocks []domain.Block,
	blocksInMCU int,
	mcuMembership []int,
	compInfos []ArithComponent,
	Ss, Se, limSe int,
	arithDCL, arithDCU [domain.NumArithTbls]uint8,
	arithACK [domain.NumArithTbls]int,
	src func() byte,
	unreadMarker *byte,
) bool {
	if d == nil || src == nil || unreadMarker == nil {
		return false
	}
	entropy := &d.State

	if entropy.Ct == -1 {
		return true // if error, do nothing
	}
	if blocksInMCU < 0 || blocksInMCU > len(blocks) || blocksInMCU > len(mcuMembership) ||
		limSe < 0 || limSe >= domain.DCTSize2 {
		entropy.Ct = -1
		return true
	}

	for blkn := 0; blkn < blocksInMCU; blkn++ {
		block := &blocks[blkn]
		ci := mcuMembership[blkn]
		if ci < 0 || ci >= len(compInfos) || ci >= domain.MaxCompsInScan {
			entropy.Ct = -1
			return true
		}
		compptr := compInfos[ci]

		// DC coefficient decoding
		tbl := compptr.DCTblNo
		dcCtx := entropy.DCContext[ci]
		if tbl < 0 || tbl >= domain.NumArithTbls || len(entropy.DCStats[tbl]) < DCStatBins || dcCtx < 0 || dcCtx > DCStatBins-17 {
			entropy.Ct = -1
			return true
		}
		st := entropy.DCStats[tbl][dcCtx:]

		if d.arithDecode(st, src, unreadMarker) == 0 {
			entropy.DCContext[ci] = 0
		} else {
			sign := d.arithDecode(st[1:], src, unreadMarker)
			st = st[2:]
			if sign != 0 {
				st = st[1:]
			}

			m := d.arithDecode(st, src, unreadMarker)
			if m != 0 {
				st = entropy.DCStats[tbl][20:]
				for d.arithDecode(st, src, unreadMarker) != 0 {
					m <<= 1
					if m == 0x8000 {
						entropy.Ct = -1
						return true
					}
					st = st[1:]
				}
			}

			dcL := int(arithDCL[tbl])
			dcU := int(arithDCU[tbl])
			if m < (1<<uint(dcL))>>1 {
				entropy.DCContext[ci] = 0
			} else if m > (1<<uint(dcU))>>1 {
				entropy.DCContext[ci] = 12 + (sign * 4)
			} else {
				entropy.DCContext[ci] = 4 + (sign * 4)
			}

			v := m
			st = st[14:]
			for m >>= 1; m != 0; m >>= 1 {
				if d.arithDecode(st, src, unreadMarker) != 0 {
					v |= m
				}
			}
			v++
			if sign != 0 {
				v = -v
			}
			entropy.LastDCVal[ci] += v
		}

		block[0] = domain.JCOEF(entropy.LastDCVal[ci])

		// AC coefficient decoding
		if limSe == 0 {
			continue
		}
		tbl = compptr.ACTblNo
		if tbl < 0 || tbl >= domain.NumArithTbls || len(entropy.ACStats[tbl]) < ACStatBins {
			entropy.Ct = -1
			return true
		}
		k := 0

		for k < limSe {
			st := entropy.ACStats[tbl][3*k:]
			if d.arithDecode(st, src, unreadMarker) != 0 {
				break // EOB
			}
			for {
				k++
				if d.arithDecode(st[1:], src, unreadMarker) != 0 {
					break
				}
				st = st[3:]
				if k >= limSe {
					entropy.Ct = -1
					return true
				}
			}

			sign := d.arithDecode(entropy.FixedBin[:], src, unreadMarker)
			st = st[2:]

			m := d.arithDecode(st, src, unreadMarker)
			if m != 0 {
				if d.arithDecode(st, src, unreadMarker) != 0 {
					m <<= 1
					acK := arithACK[tbl]
					if k <= acK {
						st = entropy.ACStats[tbl][189:]
					} else {
						st = entropy.ACStats[tbl][217:]
					}
					for d.arithDecode(st, src, unreadMarker) != 0 {
						m <<= 1
						if m == 0x8000 {
							entropy.Ct = -1
							return true
						}
						st = st[1:]
					}
				}
			}

			v := m
			st = st[14:]
			for m >>= 1; m != 0; m >>= 1 {
				if d.arithDecode(st, src, unreadMarker) != 0 {
					v |= m
				}
			}
			v++
			if sign != 0 {
				v = -v
			}
			// k is deliberately not advanced here: as in jdarith.c, the next
			// EOB test reuses the statistics bins of this coefficient index.
			block[domain.NaturalOrder[k]] = domain.JCOEF(v)
		}
	}

	return true
}

// DecodeMCUProgressive decodes one MCU's worth of arithmetic-compressed
// coefficients for a progressive JPEG scan.
// Ported from decode_mcu_DC_first, decode_mcu_AC_first,
// decode_mcu_DC_refine, and decode_mcu_AC_refine in jdarith.c.
func (d *ArithDecoder) DecodeMCUProgressive(
	blocks []domain.Block,
	blocksInMCU int,
	mcuMembership []int,
	compInfos []ArithComponent,
	Ss, Se, Ah, Al int,
	arithDCL, arithDCU [domain.NumArithTbls]uint8,
	arithACK [domain.NumArithTbls]int,
	src func() byte,
	unreadMarker *byte,
) bool {
	switch {
	case Ss == 0 && Ah == 0:
		return d.decodeMCUDCFirst(blocks, blocksInMCU, mcuMembership, compInfos, Al, arithDCL, arithDCU, src, unreadMarker)
	case Ss == 0:
		return d.decodeMCUDCRefine(blocks, blocksInMCU, Al, src, unreadMarker)
	case Ah == 0:
		return d.decodeMCUACFirst(blocks, compInfos, Ss, Se, Al, arithACK, src, unreadMarker)
	default:
		return d.decodeMCUACRefine(blocks, compInfos, Ss, Se, Al, src, unreadMarker)
	}
}

func (d *ArithDecoder) decodeMCUDCFirst(
	blocks []domain.Block,
	blocksInMCU int,
	mcuMembership []int,
	compInfos []ArithComponent,
	Al int,
	arithDCL, arithDCU [domain.NumArithTbls]uint8,
	src func() byte,
	unreadMarker *byte,
) bool {
	if d == nil || src == nil || unreadMarker == nil {
		return false
	}
	entropy := &d.State
	if entropy.Ct == -1 {
		return true
	}
	if Al < 0 || Al > 13 || blocksInMCU < 0 || blocksInMCU > len(blocks) || blocksInMCU > len(mcuMembership) {
		entropy.Ct = -1
		return true
	}

	for blkn := 0; blkn < blocksInMCU; blkn++ {
		block := &blocks[blkn]
		ci := mcuMembership[blkn]
		if ci < 0 || ci >= len(compInfos) || ci >= domain.MaxCompsInScan {
			entropy.Ct = -1
			return true
		}
		compptr := compInfos[ci]
		tbl := compptr.DCTblNo
		dcCtx := entropy.DCContext[ci]
		if tbl < 0 || tbl >= domain.NumArithTbls || len(entropy.DCStats[tbl]) < DCStatBins || dcCtx < 0 || dcCtx > DCStatBins-17 {
			entropy.Ct = -1
			return true
		}
		st := entropy.DCStats[tbl][dcCtx:]

		if d.arithDecode(st, src, unreadMarker) == 0 {
			entropy.DCContext[ci] = 0
		} else {
			sign := d.arithDecode(st[1:], src, unreadMarker)
			st = st[2:]
			if sign != 0 {
				st = st[1:]
			}

			m := d.arithDecode(st, src, unreadMarker)
			if m != 0 {
				st = entropy.DCStats[tbl][20:]
				for d.arithDecode(st, src, unreadMarker) != 0 {
					m <<= 1
					if m == 0x8000 {
						entropy.Ct = -1
						return true
					}
					st = st[1:]
				}
			}

			dcL := int(arithDCL[tbl])
			dcU := int(arithDCU[tbl])
			if m < (1<<uint(dcL))>>1 {
				entropy.DCContext[ci] = 0
			} else if m > (1<<uint(dcU))>>1 {
				entropy.DCContext[ci] = 12 + (sign * 4)
			} else {
				entropy.DCContext[ci] = 4 + (sign * 4)
			}

			v := m
			st = st[14:]
			for m >>= 1; m != 0; m >>= 1 {
				if d.arithDecode(st, src, unreadMarker) != 0 {
					v |= m
				}
			}
			v++
			if sign != 0 {
				v = -v
			}
			entropy.LastDCVal[ci] += v
		}

		block[0] = domain.JCOEF(entropy.LastDCVal[ci] << uint(Al))
	}

	return true
}

func (d *ArithDecoder) decodeMCUACFirst(
	blocks []domain.Block,
	compInfos []ArithComponent,
	Ss, Se, Al int,
	arithACK [domain.NumArithTbls]int,
	src func() byte,
	unreadMarker *byte,
) bool {
	if d == nil || src == nil || unreadMarker == nil {
		return false
	}
	entropy := &d.State
	if entropy.Ct == -1 {
		return true
	}
	if len(blocks) == 0 || len(compInfos) == 0 {
		return true
	}
	if Ss <= 0 || Se < Ss || Se >= domain.DCTSize2 || Al < 0 || Al > 13 {
		entropy.Ct = -1
		return true
	}

	block := &blocks[0]
	tbl := compInfos[0].ACTblNo
	if tbl < 0 || tbl >= domain.NumArithTbls || len(entropy.ACStats[tbl]) < ACStatBins {
		entropy.Ct = -1
		return true
	}
	k := Ss - 1
	for {
		st := entropy.ACStats[tbl][3*k:]
		if d.arithDecode(st, src, unreadMarker) != 0 {
			break
		}
		for {
			k++
			if d.arithDecode(st[1:], src, unreadMarker) != 0 {
				break
			}
			st = st[3:]
			if k >= Se {
				entropy.Ct = -1
				return true
			}
		}

		sign := d.arithDecode(entropy.FixedBin[:], src, unreadMarker)
		st = st[2:]

		m := d.arithDecode(st, src, unreadMarker)
		if m != 0 {
			if d.arithDecode(st, src, unreadMarker) != 0 {
				m <<= 1
				if k <= arithACK[tbl] {
					st = entropy.ACStats[tbl][189:]
				} else {
					st = entropy.ACStats[tbl][217:]
				}
				for d.arithDecode(st, src, unreadMarker) != 0 {
					m <<= 1
					if m == 0x8000 {
						entropy.Ct = -1
						return true
					}
					st = st[1:]
				}
			}
		}

		v := m
		st = st[14:]
		for m >>= 1; m != 0; m >>= 1 {
			if d.arithDecode(st, src, unreadMarker) != 0 {
				v |= m
			}
		}
		v++
		if sign != 0 {
			v = -v
		}
		block[domain.NaturalOrder[k]] = domain.JCOEF(v << uint(Al))
		if k >= Se {
			break
		}
	}

	return true
}

func (d *ArithDecoder) decodeMCUDCRefine(
	blocks []domain.Block,
	blocksInMCU int,
	Al int,
	src func() byte,
	unreadMarker *byte,
) bool {
	if d == nil || src == nil || unreadMarker == nil {
		return false
	}
	if d.State.Ct == -1 {
		return true
	}
	if Al < 0 || Al > 13 || blocksInMCU < 0 || blocksInMCU > len(blocks) {
		d.State.Ct = -1
		return true
	}
	st := d.State.FixedBin[:]
	p1 := domain.JCOEF(1 << uint(Al))
	for blkn := 0; blkn < blocksInMCU; blkn++ {
		if d.arithDecode(st, src, unreadMarker) != 0 {
			blocks[blkn][0] |= p1
		}
	}
	return true
}

func (d *ArithDecoder) decodeMCUACRefine(
	blocks []domain.Block,
	compInfos []ArithComponent,
	Ss, Se, Al int,
	src func() byte,
	unreadMarker *byte,
) bool {
	if d == nil || src == nil || unreadMarker == nil {
		return false
	}
	entropy := &d.State
	if entropy.Ct == -1 {
		return true
	}
	if len(blocks) == 0 || len(compInfos) == 0 {
		return true
	}
	if Ss <= 0 || Se < Ss || Se >= domain.DCTSize2 || Al < 0 || Al > 13 {
		entropy.Ct = -1
		return true
	}

	block := &blocks[0]
	tbl := compInfos[0].ACTblNo
	if tbl < 0 || tbl >= domain.NumArithTbls || len(entropy.ACStats[tbl]) < ACStatBins {
		entropy.Ct = -1
		return true
	}
	p1 := domain.JCOEF(1 << uint(Al))
	m1 := -p1

	kex := Se
	for kex > 0 {
		if block[domain.NaturalOrder[kex]] != 0 {
			break
		}
		kex--
	}

	k := Ss - 1
	for {
		st := entropy.ACStats[tbl][3*k:]
		if k >= kex {
			if d.arithDecode(st, src, unreadMarker) != 0 {
				break
			}
		}
		for {
			k++
			thisCoef := &block[domain.NaturalOrder[k]]
			if *thisCoef != 0 {
				if d.arithDecode(st[2:], src, unreadMarker) != 0 {
					if *thisCoef < 0 {
						*thisCoef += m1
					} else {
						*thisCoef += p1
					}
				}
				break
			}
			if d.arithDecode(st[1:], src, unreadMarker) != 0 {
				if d.arithDecode(entropy.FixedBin[:], src, unreadMarker) != 0 {
					*thisCoef = m1
				} else {
					*thisCoef = p1
				}
				break
			}
			st = st[3:]
			if k >= Se {
				entropy.Ct = -1
				return true
			}
		}
		if k >= Se {
			break
		}
	}

	return true
}

// ResetStats resets all statistics areas after a restart marker.
func (d *ArithDecoder) ResetStats(compsInScan int, compInfos []ArithComponent,
	progressiveMode bool, Ss, Ah, limSe int) {
	if d == nil {
		return
	}
	entropy := &d.State
	for ci := 0; ci < compsInScan && ci < len(compInfos) && ci < domain.MaxCompsInScan; ci++ {
		compptr := compInfos[ci]
		if !progressiveMode || (Ss == 0 && Ah == 0) {
			if tbl := compptr.DCTblNo; tbl >= 0 && tbl < domain.NumArithTbls {
				clear(entropy.DCStats[tbl])
			}
			entropy.LastDCVal[ci] = 0
			entropy.DCContext[ci] = 0
		}
		if (!progressiveMode && limSe != 0) || (progressiveMode && Ss != 0) {
			if tbl := compptr.ACTblNo; tbl >= 0 && tbl < domain.NumArithTbls {
				clear(entropy.ACStats[tbl])
			}
		}
	}
	entropy.C = 0
	entropy.A = 0
	entropy.Ct = -16
}
