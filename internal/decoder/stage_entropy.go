package decoder

import (
	"errors"
	"fmt"

	"github.com/dh-kam/djpeg-go/internal/domain"
	"github.com/dh-kam/djpeg-go/internal/entropy"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

// scanCursor is the position and restart state of one scan's entropy-coded
// segment, shared by every entropy decoder implementation.
type scanCursor struct {
	d             *marker.Decompressor
	segment       []byte
	perm          entropy.BitReadState
	saved         entropy.SavableState
	work          entropy.BitReadWorkingState
	membershipBuf [domain.MaxBlocksInMCU]int
	membership    []int

	restartsToGo   int
	nextRestartNum int
	insufficient   bool
	unreadMarker   byte
}

func (c *scanCursor) init(d *marker.Decompressor) {
	c.d = d
	blocksInMCU := d.BlocksInMCU
	if blocksInMCU < 0 {
		blocksInMCU = 0
	}
	if blocksInMCU > len(d.MCUMembership) {
		blocksInMCU = len(d.MCUMembership)
	}
	if blocksInMCU > len(c.membershipBuf) {
		blocksInMCU = len(c.membershipBuf)
	}
	c.membership = c.membershipBuf[:blocksInMCU]
	copy(c.membership, d.MCUMembership[:blocksInMCU])
}

func (c *scanCursor) resetState(segment []byte) {
	c.segment = segment
	c.restartsToGo = int(c.d.RestartInterval)
	c.nextRestartNum = 0
	c.insufficient = false
	c.unreadMarker = 0
	c.perm = entropy.BitReadState{}
	c.saved = entropy.SavableState{}
	c.work = entropy.BitReadWorkingState{}
}

// beginMCU resynchronizes at a restart marker when the restart interval has
// elapsed. onRestart lets a decoder reset its own statistics.
func (c *scanCursor) beginMCU(onRestart func()) error {
	if c.d.RestartInterval == 0 {
		return nil
	}
	if c.restartsToGo == 0 {
		if err := c.processRestart(onRestart); err != nil {
			return err
		}
	}
	c.restartsToGo--
	return nil
}

func (c *scanCursor) processRestart(onRestart func()) error {
	if err := c.consumeRestartMarker(); err != nil {
		return err
	}
	c.saved = entropy.SavableState{}
	c.insufficient = false
	c.restartsToGo = int(c.d.RestartInterval)
	c.perm = entropy.BitReadState{}
	c.work.GetBuffer = 0
	c.work.BitsLeft = 0
	if onRestart != nil {
		onRestart()
	}
	return nil
}

// matchRestartAction classifies a found marker against the expected modulo-8
// restart sequence (mirroring jpeg_resync_to_restart in jdmarker.c):
//
//	0: exact match — consume marker and stop scanning
//	1: future restart (dist 1..2) or non-restart marker — keep unread and stop
//	2: stale/past restart (dist 3..7) — discard marker and keep scanning
func matchRestartAction(found byte, nextRestartNum int) int {
	if found < marker.M_RST0 || found > marker.M_RST7 {
		return 1
	}
	dist := (int(found-marker.M_RST0) - nextRestartNum) & 7
	if dist == 0 {
		return 0
	}
	if dist <= 2 {
		return 1
	}
	return 2
}

func (c *scanCursor) consumeRestartMarker() error {
	desired := c.nextRestartNum
	c.nextRestartNum = (c.nextRestartNum + 1) & 7

	if c.unreadMarker != 0 {
		switch matchRestartAction(c.unreadMarker, desired) {
		case 0:
			c.unreadMarker = 0
			return nil
		case 1:
			return nil
		default:
			c.unreadMarker = 0
		}
	}

	data := c.work.NextInputByte
	bytesInBuffer := c.work.BytesInBuffer
	for scanned := 0; bytesInBuffer > 0; scanned++ {
		if scanned&4095 == 4095 {
			if err := c.d.ContextErr(); err != nil {
				c.work.NextInputByte = data
				c.work.BytesInBuffer = bytesInBuffer
				return err
			}
		}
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
		switch matchRestartAction(next, desired) {
		case 0:
			c.work.NextInputByte = data
			c.work.BytesInBuffer = bytesInBuffer
			return nil
		case 1:
			c.unreadMarker = next
			c.work.NextInputByte = data
			c.work.BytesInBuffer = bytesInBuffer
			return nil
		default:
			// Past/out-of-sequence restart marker: discard and keep scanning.
		}
	}
	c.work.NextInputByte = data
	c.work.BytesInBuffer = bytesInBuffer
	return nil
}

func validateProgressiveParams(d *marker.Decompressor) error {
	if !d.ProgressiveMode {
		return nil
	}
	if d.Ss < 0 || d.Ss >= domain.DCTSize2 || d.Se < d.Ss || d.Se >= domain.DCTSize2 {
		return marker.ErrBadProgression
	}
	if d.Ah < 0 || d.Ah > 13 || d.Al < 0 || d.Al > 13 {
		return marker.ErrBadProgression
	}
	if d.Ss == 0 && d.Se != 0 {
		return marker.ErrBadProgression
	}
	if d.Ss != 0 && d.BlocksInMCU != 1 {
		return marker.ErrBadProgression
	}
	return nil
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

const (
	huffModeSequential uint8 = iota
	huffModeDCFirst
	huffModeDCRefine
	huffModeACFirst
	huffModeACRefine
)

type huffmanDecoder struct {
	scanCursor
	dcTablesBuf [domain.MaxBlocksInMCU]*entropy.DerivedHuffTable
	acTablesBuf [domain.MaxBlocksInMCU]*entropy.DerivedHuffTable
	dcTables    []*entropy.DerivedHuffTable
	acTables    []*entropy.DerivedHuffTable
	ownedTables [2 * domain.NumHuffTbls]*entropy.DerivedHuffTable
	ownedCount  int
	mode        uint8
}

var (
	_ mcuDecoder               = (*huffmanDecoder)(nil)
	_ fastSequentialMCUDecoder = (*huffmanDecoder)(nil)
	_ releasableMCUDecoder     = (*huffmanDecoder)(nil)
)

func newHuffmanDecoder(d *marker.Decompressor) (*huffmanDecoder, error) {
	if err := validateProgressiveParams(d); err != nil {
		return nil, err
	}
	if d.BlocksInMCU <= 0 || d.BlocksInMCU > domain.MaxBlocksInMCU {
		return nil, marker.ErrBadMCUSize
	}
	h := &huffmanDecoder{}
	h.scanCursor.init(d)
	if err := h.buildTables(); err != nil {
		h.Release()
		return nil, err
	}
	if d.ProgressiveMode {
		switch {
		case d.Ss == 0 && d.Ah == 0:
			h.mode = huffModeDCFirst
		case d.Ss == 0:
			h.mode = huffModeDCRefine
		case d.Ah == 0:
			h.mode = huffModeACFirst
		default:
			h.mode = huffModeACRefine
		}
	} else {
		h.mode = huffModeSequential
	}
	return h, nil
}

func (h *huffmanDecoder) buildTables() error {
	d := h.d
	blocksInMCU := d.BlocksInMCU
	h.dcTables = h.dcTablesBuf[:blocksInMCU]
	h.acTables = h.acTablesBuf[:blocksInMCU]
	var dcCache [domain.NumHuffTbls]*entropy.DerivedHuffTable
	var acCache [domain.NumHuffTbls]*entropy.DerivedHuffTable
	// DC refinement scans (Ss==0 && Ah>0) read raw bits and need no DC Huffman table.
	needDCTables := !d.ProgressiveMode || (d.Ss == 0 && d.Ah == 0)
	needACTables := !d.ProgressiveMode || d.Se != 0

	for blkn := 0; blkn < blocksInMCU; blkn++ {
		ci := d.MCUMembership[blkn]
		if ci < 0 || ci >= d.CompsInScan || ci >= len(d.CurCompInfo) {
			return marker.ErrBadMCUSize
		}
		comp := d.CurCompInfo[ci]
		if comp == nil {
			return marker.ErrBadMCUSize
		}

		if needDCTables {
			dcTblNo := comp.DCTblNo
			if dcTblNo < 0 || dcTblNo >= domain.NumHuffTbls {
				return marker.ErrBadDHTIndex
			}
			if derived := dcCache[dcTblNo]; derived != nil {
				h.dcTables[blkn] = derived
			} else {
				tbl := d.DCHuffTbls[dcTblNo]
				if tbl == nil {
					return fmt.Errorf("%w: missing DC Huffman table %d", marker.ErrBadHuffTable, dcTblNo)
				}
				derived, err := entropy.MakeDerivedHuffTableForClass(tbl, true)
				if err != nil {
					return fmt.Errorf("%w: %w", marker.ErrBadHuffTable, err)
				}
				dcCache[dcTblNo] = derived
				h.ownedTables[h.ownedCount] = derived
				h.ownedCount++
				h.dcTables[blkn] = derived
			}
		}

		if needACTables {
			acTblNo := comp.ACTblNo
			if acTblNo < 0 || acTblNo >= domain.NumHuffTbls {
				return marker.ErrBadDHTIndex
			}
			if derived := acCache[acTblNo]; derived != nil {
				h.acTables[blkn] = derived
			} else {
				tbl := d.ACHuffTbls[acTblNo]
				if tbl == nil {
					return fmt.Errorf("%w: missing AC Huffman table %d", marker.ErrBadHuffTable, acTblNo)
				}
				derived, err := entropy.MakeDerivedHuffTableForClass(tbl, false)
				if err != nil {
					return fmt.Errorf("%w: %w", marker.ErrBadHuffTable, err)
				}
				acCache[acTblNo] = derived
				h.ownedTables[h.ownedCount] = derived
				h.ownedCount++
				h.acTables[blkn] = derived
			}
		}
	}
	return nil
}

func (h *huffmanDecoder) Release() {
	for i := 0; i < h.ownedCount; i++ {
		entropy.ReleaseDerivedHuffTable(h.ownedTables[i])
		h.ownedTables[i] = nil
	}
	h.ownedCount = 0
	h.dcTables = nil
	h.acTables = nil
	h.dcTablesBuf = [domain.MaxBlocksInMCU]*entropy.DerivedHuffTable{}
	h.acTablesBuf = [domain.MaxBlocksInMCU]*entropy.DerivedHuffTable{}
}

func (h *huffmanDecoder) Start(segment []byte) {
	h.resetState(segment)
	entropy.InitBitReader(&h.work, segment)
}

func (h *huffmanDecoder) CanFastSequential() bool {
	return h.mode == huffModeSequential
}

func (h *huffmanDecoder) DecodeMCUFast(blocks []domain.Block, dirtyMask *uint16) (uint16, error) {
	if err := h.beginMCU(nil); err != nil {
		return 0, err
	}
	dcOnly, ok := entropy.DecodeMCUSequentialFast(
		&h.work, &h.perm, &h.saved, blocks,
		h.dcTables, h.acTables, h.d.BlocksInMCU, h.membership,
		dirtyMask, &h.insufficient, &h.unreadMarker,
	)
	if !ok {
		h.insufficient = true
	}
	return dcOnly, nil
}

func (h *huffmanDecoder) DecodeMCU(blocks []domain.Block) error {
	if err := h.beginMCU(nil); err != nil {
		return err
	}
	d := h.d
	switch h.mode {
	case huffModeSequential:
		if !entropy.DecodeMCUSequential(
			&h.work, &h.perm, &h.saved, blocks,
			h.dcTables, h.acTables, d.BlocksInMCU, h.membership,
			0, &h.restartsToGo, &h.insufficient, &h.unreadMarker,
		) {
			h.insufficient = true
		}
		return nil
	case huffModeDCFirst:
		if !entropy.DecodeMCUDCFirst(
			&h.work, &h.perm, &h.saved, blocks, h.dcTables,
			d.BlocksInMCU, h.membership, d.Al,
			0, &h.restartsToGo, &h.insufficient, &h.unreadMarker,
		) {
			h.insufficient = true
		}
		return nil
	case huffModeDCRefine:
		if h.insufficient {
			return nil
		}
		if !entropy.DecodeMCUDCRefine(
			&h.work, &h.perm, blocks, d.BlocksInMCU, d.Al,
			0, &h.restartsToGo, &h.unreadMarker,
		) {
			h.insufficient = true
		}
		return nil
	case huffModeACFirst:
		if d.BlocksInMCU != 1 || len(blocks) == 0 {
			return errors.New("jpeg: progressive AC scan must contain one block per MCU")
		}
		if !entropy.DecodeMCUACFirst(
			&h.work, &h.perm, &h.saved, &blocks[0], h.acTables[0],
			d.Ss, d.Se, d.Al,
			0, &h.restartsToGo, &h.insufficient, &h.unreadMarker,
		) {
			h.insufficient = true
		}
		return nil
	default:
		if d.BlocksInMCU != 1 || len(blocks) == 0 {
			return errors.New("jpeg: progressive AC refinement scan must contain one block per MCU")
		}
		if !entropy.DecodeMCUACRefine(
			&h.work, &h.perm, &h.saved, &blocks[0], h.acTables[0],
			d.Ss, d.Se, d.Al,
			0, &h.restartsToGo, &h.insufficient, &h.unreadMarker,
		) {
			h.insufficient = true
		}
		return nil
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
	if err := validateProgressiveParams(d); err != nil {
		return nil, err
	}
	if d.BlocksInMCU <= 0 || d.BlocksInMCU > domain.MaxBlocksInMCU {
		return nil, marker.ErrBadMCUSize
	}
	if d.CompsInScan <= 0 || d.CompsInScan > len(d.CurCompInfo) {
		return nil, fmt.Errorf("%w: missing arithmetic component", marker.ErrBadComponentID)
	}
	for ci := 0; ci < d.CompsInScan; ci++ {
		comp := d.CurCompInfo[ci]
		if comp == nil {
			return nil, fmt.Errorf("%w: missing arithmetic component", marker.ErrBadComponentID)
		}
		if comp.DCTblNo < 0 || comp.DCTblNo >= domain.NumArithTbls ||
			comp.ACTblNo < 0 || comp.ACTblNo >= domain.NumArithTbls {
			return nil, fmt.Errorf("%w: arithmetic table selector out of range", marker.ErrDACIndex)
		}
	}
	a := &arithmeticDecoder{arith: entropy.NewArithDecoder()}
	a.scanCursor.init(d)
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
	if err := a.beginArithMCU(); err != nil {
		return err
	}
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

func (a *arithmeticDecoder) beginArithMCU() error {
	if a.d.RestartInterval == 0 {
		return nil
	}
	if a.restartsToGo == 0 {
		if err := a.consumeArithRestartMarker(); err != nil {
			return err
		}
		a.saved = entropy.SavableState{}
		a.insufficient = false
		a.restartsToGo = int(a.d.RestartInterval)
		a.resetStats()
	}
	a.restartsToGo--
	return nil
}

func (a *arithmeticDecoder) consumeArithRestartMarker() error {
	desired := a.nextRestartNum
	a.nextRestartNum = (a.nextRestartNum + 1) & 7

	if a.unreadMarker != 0 {
		switch matchRestartAction(a.unreadMarker, desired) {
		case 0:
			a.unreadMarker = 0
			return nil
		case 1:
			return nil
		default:
			a.unreadMarker = 0
		}
	}

	for scanned := 0; a.srcPos < len(a.segment); scanned++ {
		if scanned&4095 == 4095 {
			if err := a.d.ContextErr(); err != nil {
				return err
			}
		}
		b := a.segment[a.srcPos]
		a.srcPos++
		if b != 0xFF {
			continue
		}
		for a.srcPos < len(a.segment) && a.segment[a.srcPos] == 0xFF {
			a.srcPos++
		}
		if a.srcPos >= len(a.segment) {
			break
		}
		next := a.segment[a.srcPos]
		a.srcPos++
		if next == 0x00 {
			continue
		}
		switch matchRestartAction(next, desired) {
		case 0:
			return nil
		case 1:
			a.unreadMarker = next
			return nil
		default:
			// Past/out-of-sequence restart marker: discard and keep scanning.
		}
	}
	return nil
}

func (a *arithmeticDecoder) resetStats() {
	d := a.d
	a.arith.ResetStats(d.CompsInScan, a.comps, d.ProgressiveMode, d.Ss, d.Ah, d.LimSe)
}

func (a *arithmeticDecoder) nextByte() byte {
	if a.srcPos >= len(a.segment) {
		if a.unreadMarker == 0 {
			a.unreadMarker = marker.M_EOI
		}
		return 0
	}
	b := a.segment[a.srcPos]
	a.srcPos++
	return b
}
