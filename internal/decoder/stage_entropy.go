package decoder

import (
	"errors"

	"github.com/dh-kam/djpeg-go/internal/domain"
	"github.com/dh-kam/djpeg-go/internal/entropy"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

// scanCursor is the position and restart state of one scan's entropy-coded
// segment, shared by every entropy decoder implementation.
type scanCursor struct {
	d          *marker.Decompressor
	segment    []byte
	perm       entropy.BitReadState
	saved      entropy.SavableState
	work       entropy.BitReadWorkingState
	membership []int

	restartsToGo int
	insufficient bool
	unreadMarker byte
}

func newScanCursor(d *marker.Decompressor) scanCursor {
	c := scanCursor{d: d, membership: make([]int, d.BlocksInMCU)}
	copy(c.membership, d.MCUMembership[:d.BlocksInMCU])
	return c
}

func (c *scanCursor) resetState(segment []byte) {
	c.segment = segment
	c.restartsToGo = int(c.d.RestartInterval)
	c.insufficient = false
	c.unreadMarker = 0
	c.perm = entropy.BitReadState{}
	c.saved = entropy.SavableState{}
	c.work = entropy.BitReadWorkingState{}
}

// beginMCU resynchronizes at a restart marker when the restart interval has
// elapsed. onRestart lets a decoder reset its own statistics.
func (c *scanCursor) beginMCU(onRestart func()) {
	if c.d.RestartInterval == 0 {
		return
	}
	if c.restartsToGo == 0 {
		c.processRestart(onRestart)
	}
	c.restartsToGo--
}

func (c *scanCursor) processRestart(onRestart func()) {
	c.consumeRestartMarker()
	c.saved = entropy.SavableState{}
	c.insufficient = false
	c.restartsToGo = int(c.d.RestartInterval)
	c.perm = entropy.BitReadState{}
	c.work.GetBuffer = 0
	c.work.BitsLeft = 0
	if onRestart != nil {
		onRestart()
	}
}

func (c *scanCursor) consumeRestartMarker() {
	if c.unreadMarker >= marker.M_RST0 && c.unreadMarker <= marker.M_RST7 {
		c.unreadMarker = 0
		return
	}
	if c.unreadMarker != 0 {
		return
	}

	data := c.work.NextInputByte
	bytesInBuffer := c.work.BytesInBuffer
	for bytesInBuffer > 0 {
		b := data[0]
		data = data[1:]
		bytesInBuffer--
		if b != 0xFF {
			continue
		}
		for bytesInBuffer > 0 && data[0] == 0xFF {
			data = data[1:]
			bytesInBuffer--
		}
		if bytesInBuffer == 0 {
			break
		}
		next := data[0]
		data = data[1:]
		bytesInBuffer--
		if next == 0x00 {
			continue
		}
		if next < marker.M_RST0 || next > marker.M_RST7 {
			c.unreadMarker = next
		}
		break
	}
	c.work.NextInputByte = data
	c.work.BytesInBuffer = bytesInBuffer
}

// newEntropyDecoder creates the decoder for the scan the parser has reached:
// Huffman or arithmetic, sequential or progressive.
func newEntropyDecoder(d *marker.Decompressor) (mcuDecoder, error) {
	if d.ArithCodeFlag {
		return newArithmeticDecoder(d)
	}
	return newHuffmanDecoder(d)
}

// --- Huffman ---------------------------------------------------------------

type huffmanDecoder struct {
	scanCursor
	dcTables, acTables []*entropy.DerivedHuffTable
	decode             func(blocks []domain.Block) error
}

var _ mcuDecoder = (*huffmanDecoder)(nil)

func newHuffmanDecoder(d *marker.Decompressor) (*huffmanDecoder, error) {
	h := &huffmanDecoder{scanCursor: newScanCursor(d)}
	if err := h.buildTables(); err != nil {
		return nil, err
	}
	if d.ProgressiveMode {
		h.decode = h.progressiveScan()
	} else {
		h.decode = h.sequential
	}
	return h, nil
}

func (h *huffmanDecoder) buildTables() error {
	d := h.d
	blocksInMCU := d.BlocksInMCU
	h.dcTables = make([]*entropy.DerivedHuffTable, blocksInMCU)
	h.acTables = make([]*entropy.DerivedHuffTable, blocksInMCU)
	dcCache := make(map[int]*entropy.DerivedHuffTable)
	acCache := make(map[int]*entropy.DerivedHuffTable)
	needDCTables := !d.ProgressiveMode || d.Ss == 0
	needACTables := !d.ProgressiveMode || d.Se != 0

	for blkn := 0; blkn < blocksInMCU; blkn++ {
		ci := d.MCUMembership[blkn]
		comp := d.CurCompInfo[ci]

		if needDCTables {
			dcTblNo := comp.DCTblNo
			if derived, ok := dcCache[dcTblNo]; ok {
				h.dcTables[blkn] = derived
			} else {
				tbl := d.DCHuffTbls[dcTblNo]
				if tbl == nil {
					return errors.New("jpeg: missing DC Huffman table")
				}
				derived, err := entropy.MakeDerivedHuffTable(copyHuffTable(tbl))
				if err != nil {
					return err
				}
				dcCache[dcTblNo] = derived
				h.dcTables[blkn] = derived
			}
		}

		if needACTables {
			acTblNo := comp.ACTblNo
			if derived, ok := acCache[acTblNo]; ok {
				h.acTables[blkn] = derived
			} else {
				tbl := d.ACHuffTbls[acTblNo]
				if tbl == nil {
					return errors.New("jpeg: missing AC Huffman table")
				}
				derived, err := entropy.MakeDerivedHuffTable(copyHuffTable(tbl))
				if err != nil {
					return err
				}
				acCache[acTblNo] = derived
				h.acTables[blkn] = derived
			}
		}
	}
	return nil
}

// copyHuffTable gives the derived table its own copy of the definition.
func copyHuffTable(t *domain.HuffTable) *domain.HuffTable {
	c := *t
	return &c
}

func (h *huffmanDecoder) Start(segment []byte) {
	h.resetState(segment)
	entropy.InitBitReader(&h.work, segment)
}

func (h *huffmanDecoder) DecodeMCU(blocks []domain.Block) error {
	h.beginMCU(nil)
	return h.decode(blocks)
}

func (h *huffmanDecoder) sequential(blocks []domain.Block) error {
	_ = entropy.DecodeMCUSequential(
		&h.work, &h.perm, &h.saved, blocks,
		h.dcTables, h.acTables, h.d.BlocksInMCU, h.membership,
		0, &h.restartsToGo, &h.insufficient, &h.unreadMarker,
	)
	return nil
}

// progressiveScan selects the decoding routine for the scan's spectral
// selection and successive approximation parameters.
func (h *huffmanDecoder) progressiveScan() func([]domain.Block) error {
	d := h.d
	switch {
	case d.Ss == 0 && d.Ah == 0:
		return func(blocks []domain.Block) error {
			_ = entropy.DecodeMCUDCFirst(
				&h.work, &h.perm, &h.saved, blocks, h.dcTables,
				d.BlocksInMCU, h.membership, d.Al,
				0, &h.restartsToGo, &h.insufficient, &h.unreadMarker,
			)
			return nil
		}
	case d.Ss == 0:
		return func(blocks []domain.Block) error {
			_ = entropy.DecodeMCUDCRefine(
				&h.work, &h.perm, blocks, d.BlocksInMCU, d.Al,
				0, &h.restartsToGo, &h.unreadMarker,
			)
			return nil
		}
	case d.Ah == 0:
		return func(blocks []domain.Block) error {
			if d.BlocksInMCU != 1 {
				return errors.New("jpeg: progressive AC scan must contain one block per MCU")
			}
			_ = entropy.DecodeMCUACFirst(
				&h.work, &h.perm, &h.saved, &blocks[0], h.acTables[0],
				d.Ss, d.Se, d.Al,
				0, &h.restartsToGo, &h.insufficient, &h.unreadMarker,
			)
			return nil
		}
	default:
		return func(blocks []domain.Block) error {
			if d.BlocksInMCU != 1 {
				return errors.New("jpeg: progressive AC refinement scan must contain one block per MCU")
			}
			_ = entropy.DecodeMCUACRefine(
				&h.work, &h.perm, &h.saved, &blocks[0], h.acTables[0],
				d.Ss, d.Se, d.Al,
				0, &h.restartsToGo, &h.insufficient, &h.unreadMarker,
			)
			return nil
		}
	}
}

// --- Arithmetic ------------------------------------------------------------

type arithmeticDecoder struct {
	scanCursor
	arith  *entropy.ArithDecoder
	comps  []entropy.ArithComponent
	srcPos int

	dcL, dcU [domain.NumArithTbls]uint8
	acK      [domain.NumArithTbls]int
}

var _ mcuDecoder = (*arithmeticDecoder)(nil)

func newArithmeticDecoder(d *marker.Decompressor) (*arithmeticDecoder, error) {
	for ci := 0; ci < d.CompsInScan; ci++ {
		comp := d.CurCompInfo[ci]
		if comp == nil {
			return nil, errors.New("jpeg: missing arithmetic component")
		}
		if comp.DCTblNo < 0 || comp.DCTblNo >= domain.NumArithTbls ||
			comp.ACTblNo < 0 || comp.ACTblNo >= domain.NumArithTbls {
			return nil, errors.New("jpeg: unsupported arithmetic table selector")
		}
	}
	a := &arithmeticDecoder{scanCursor: newScanCursor(d), arith: entropy.NewArithDecoder()}
	a.comps = make([]entropy.ArithComponent, d.CompsInScan)
	for ci := 0; ci < d.CompsInScan; ci++ {
		comp := d.CurCompInfo[ci]
		a.comps[ci] = entropy.ArithComponent{DCTblNo: comp.DCTblNo, ACTblNo: comp.ACTblNo}
	}
	for i := 0; i < domain.NumArithTbls; i++ {
		a.dcL[i] = d.ArithDCL[i]
		a.dcU[i] = d.ArithDCU[i]
		a.acK[i] = int(d.ArithACK[i])
	}
	a.arith.InitPass(d.ProgressiveMode, d.CompsInScan, a.comps, d.LimSe, d.Ss, d.Se, d.Ah, d.Al)
	return a, nil
}

func (a *arithmeticDecoder) Start(segment []byte) {
	a.resetState(segment)
	a.srcPos = 0
}

func (a *arithmeticDecoder) DecodeMCU(blocks []domain.Block) error {
	a.beginMCU(a.resetStats)
	d := a.d
	if d.ProgressiveMode {
		a.arith.DecodeMCUProgressive(blocks, d.BlocksInMCU, a.membership, a.comps,
			d.Ss, d.Se, d.Ah, d.Al, a.dcL, a.dcU, a.acK, a.nextByte, &a.unreadMarker)
		return nil
	}
	a.arith.DecodeMCUSequential(blocks, d.BlocksInMCU, a.membership, a.comps,
		d.Ss, d.Se, d.LimSe, a.dcL, a.dcU, a.acK, a.nextByte, &a.unreadMarker)
	return nil
}

func (a *arithmeticDecoder) resetStats() {
	d := a.d
	a.arith.ResetStats(d.CompsInScan, a.comps, d.ProgressiveMode, d.Ss, d.Ah, d.LimSe)
}

func (a *arithmeticDecoder) nextByte() byte {
	if a.srcPos >= len(a.segment) {
		return 0
	}
	b := a.segment[a.srcPos]
	a.srcPos++
	return b
}
