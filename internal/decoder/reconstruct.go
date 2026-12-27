package decoder

import (
	"errors"
	"fmt"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

func (dec *Decoder) renderCoefficientComponents(components []CoefficientComponent) error {
	numComps := dec.p.FrameInfo().NumComponents
	if len(dec.componentBuf) < numComps {
		return errors.New("jpeg: missing progressive component buffer")
	}
	for ci, coefficients := range components {
		if ci >= numComps || ci >= len(dec.componentBuf) {
			continue
		}
		comp, ok := dec.p.Component(ci)
		if !ok || !comp.ComponentNeeded {
			continue
		}
		compBuf := dec.componentBuf[ci]
		if len(compBuf) == 0 {
			continue
		}
		if err := dec.renderCoefficientComponent(comp, coefficients, compBuf, ci); err != nil {
			return err
		}
	}
	return nil
}

func (dec *Decoder) renderCoefficientComponent(comp Component, coefficients CoefficientComponent, compBuf [][]byte, tableIndex int) error {
	dctRows := comp.DCTVScaledSize
	dctCols := comp.DCTHScaledSize
	if dctRows <= 0 || dctRows > len(dec.outputBuf) || dctCols <= 0 {
		return fmt.Errorf("%w: invalid progressive IDCT size %dx%d", ErrDecodeFailed, dctCols, dctRows)
	}
	flatIDCT := dec.flatIDCT
	var flat []byte
	var stride int
	if flatIDCT != nil && tableIndex < len(dec.compFlat) && tableIndex < len(dec.compStride) {
		f := dec.compFlat[tableIndex]
		s := dec.compStride[tableIndex]
		if s > 0 && len(f) == len(compBuf)*s {
			flat = f
			stride = s
		}
	}
	for blockY := 0; blockY < coefficients.HeightInBlocks; blockY++ {
		if err := dec.checkContext(); err != nil {
			return err
		}
		rowOffset := blockY * dctRows
		if rowOffset >= len(compBuf) {
			break
		}
		if flat != nil && rowOffset+dctRows <= len(compBuf) {
			baseOff := rowOffset * stride
			rowWidth := len(compBuf[rowOffset])
			for blockX := 0; blockX < coefficients.WidthInBlocks; blockX++ {
				if blockX&63 == 63 {
					if err := dec.checkContext(); err != nil {
						return err
					}
				}
				blockIndex := blockY*coefficients.WidthInBlocks + blockX
				if blockIndex >= len(coefficients.Blocks) {
					break
				}
				outputCol := blockX * dctCols
				if outputCol < 0 || outputCol+dctCols > rowWidth {
					continue
				}
				flatIDCT.BlockFlat(tableIndex, coefficients.Blocks[blockIndex][:], flat[baseOff+outputCol:], stride, dctRows, dctCols, false)
			}
			continue
		}
		outputBuf := dec.outputBuf[:dctRows]
		for row := 0; row < dctRows; row++ {
			bufRow := rowOffset + row
			if bufRow < len(compBuf) {
				outputBuf[row] = compBuf[bufRow]
			} else {
				outputBuf[row] = compBuf[len(compBuf)-1]
			}
		}
		for blockX := 0; blockX < coefficients.WidthInBlocks; blockX++ {
			if blockX&63 == 63 {
				if err := dec.checkContext(); err != nil {
					return err
				}
			}
			blockIndex := blockY*coefficients.WidthInBlocks + blockX
			if blockIndex >= len(coefficients.Blocks) {
				break
			}
			outputCol := blockX * dctCols
			if outputCol < 0 || outputCol+dctCols > len(outputBuf[0]) {
				continue
			}
			dec.idct.Block(tableIndex, coefficients.Blocks[blockIndex][:], outputBuf, outputCol, dctRows, dctCols)
		}
	}
	return nil
}

// compRowPlan holds the per-iMCU-row geometry and contiguous flat-plane offsets
// for one scan component, hoisted out of the per-MCU reconstruction loop.
type compRowPlan struct {
	compIndex   int
	needed      bool
	mcuWidth    int
	mcuHeight   int
	mcuBlocks   int
	lastColW    int
	sampleWidth int
	dctRows     int
	dctCols     int
	rowOffset   int
	slotBase    int
	logicalRows int
	numRows     int
	rowWidth    int
	flat        []byte
	stride      int
	rowOff      [domain.MaxSampFactor]int
}

func (dec *Decoder) prepareIMCURowPlans(plans *[domain.MaxCompsInScan]compRowPlan) int {
	n := dec.scan.CompsInScan
	if n > len(plans) {
		n = len(plans)
	}
	streaming := dec.streaming
	useFlat := dec.flatIDCT != nil
	for ci := 0; ci < n; ci++ {
		comp := &dec.scan.Comps[ci]
		p := &plans[ci]
		if !comp.Valid {
			p.needed = false
			p.mcuBlocks = 0
			continue
		}
		p.mcuBlocks = comp.MCUBlocks
		if !comp.ComponentNeeded || comp.ComponentIndex < 0 || comp.ComponentIndex >= len(dec.componentBuf) {
			p.needed = false
			continue
		}
		compBuf := dec.componentBuf[comp.ComponentIndex]
		numRows := len(compBuf)
		dctRows := comp.DCVScaledSize
		dctCols := comp.DCHScaledSize
		if numRows == 0 || dctRows <= 0 || dctRows > len(dec.outputBuf) || dctCols <= 0 {
			p.needed = false
			continue
		}
		rowWidth := len(compBuf[0])
		stepRows := comp.MCUHeight * dctRows
		rowOffset := dec.currentIMCURow * stepRows
		slotBase := 0
		logicalRows := numRows
		if streaming {
			if comp.ComponentIndex < len(dec.planeHeights) {
				logicalRows = dec.planeHeights[comp.ComponentIndex]
			}
			if numRows != stepRows {
				slotBase = rowOffset % numRows
			}
		}

		p.compIndex = comp.ComponentIndex
		p.needed = true
		p.mcuWidth = comp.MCUWidth
		p.mcuHeight = comp.MCUHeight
		p.lastColW = comp.LastColWidth
		p.sampleWidth = comp.MCUSampleWidth
		p.dctRows = dctRows
		p.dctCols = dctCols
		p.rowOffset = rowOffset
		p.slotBase = slotBase
		p.logicalRows = logicalRows
		p.numRows = numRows
		p.rowWidth = rowWidth

		var flat []byte
		var stride int
		if useFlat && comp.ComponentIndex < len(dec.compFlat) && comp.ComponentIndex < len(dec.compStride) {
			f := dec.compFlat[comp.ComponentIndex]
			s := dec.compStride[comp.ComponentIndex]
			if s == rowWidth && s > 0 && len(f) == numRows*s {
				flat = f
				stride = s
			}
		}
		p.flat = flat
		p.stride = stride

		for y := 0; y < comp.MCUHeight && y < len(p.rowOff); y++ {
			if flat == nil {
				p.rowOff[y] = -1
				continue
			}
			if streaming {
				if rowOffset+(y+1)*dctRows <= logicalRows && slotBase+(y+1)*dctRows <= numRows {
					p.rowOff[y] = (slotBase + y*dctRows) * stride
				} else {
					p.rowOff[y] = -1
				}
			} else {
				if rowOffset+(y+1)*dctRows <= numRows {
					p.rowOff[y] = (rowOffset + y*dctRows) * stride
				} else {
					p.rowOff[y] = -1
				}
			}
		}
	}
	return n
}

func (dec *Decoder) routeBlocksPlanned(blocks []domain.Block, mcuCol int, dcOnlyMask uint16, plans *[domain.MaxCompsInScan]compRowPlan, numScanComps int) {
	blkIdx := 0
	lastMCUCol := dec.scan.MCUsPerRow - 1
	flatIDCT := dec.flatIDCT

	for ci := 0; ci < numScanComps; ci++ {
		p := &plans[ci]
		if !p.needed {
			blkIdx += p.mcuBlocks
			continue
		}
		usefulWidth := p.mcuWidth
		if mcuCol == lastMCUCol {
			usefulWidth = p.lastColW
		}
		startCol := mcuCol * p.sampleWidth
		for yIndex := 0; yIndex < p.mcuHeight; yIndex++ {
			if flatIDCT != nil && yIndex < len(p.rowOff) && p.rowOff[yIndex] >= 0 {
				baseOff := p.rowOff[yIndex]
				outputCol := startCol
				for xIndex := 0; xIndex < usefulWidth; xIndex++ {
					b := blkIdx + xIndex
					if b >= len(blocks) || outputCol < 0 || outputCol+p.dctCols > p.rowWidth {
						break
					}
					dcOnly := (dcOnlyMask & (1 << uint(b))) != 0
					flatIDCT.BlockFlat(ci, blocks[b][:], p.flat[baseOff+outputCol:], p.stride, p.dctRows, p.dctCols, dcOnly)
					outputCol += p.dctCols
				}
			} else {
				dec.routeBlockStripFallback(ci, p, yIndex, blocks, blkIdx, usefulWidth, startCol)
			}
			blkIdx += p.mcuWidth
		}
	}
}

func (dec *Decoder) routeBlockStripFallback(ci int, p *compRowPlan, yIndex int, blocks []domain.Block, blkIdx, usefulWidth, startCol int) {
	compBuf := dec.componentBuf[p.compIndex]
	dctSize := p.dctRows
	outputBuf := dec.outputBuf[:dctSize]
	if dec.streaming && p.rowOffset+(yIndex+1)*dctSize <= p.logicalRows && p.slotBase+(yIndex+1)*dctSize <= p.numRows {
		base := p.slotBase + yIndex*dctSize
		for row := 0; row < dctSize; row++ {
			outputBuf[row] = compBuf[base+row]
		}
	} else {
		for row := 0; row < dctSize; row++ {
			bufRow := p.rowOffset + yIndex*dctSize + row
			if dec.streaming {
				if bufRow >= p.logicalRows {
					bufRow = p.logicalRows - 1
				}
				outputBuf[row] = compBuf[bufRow%p.numRows]
			} else if bufRow < p.numRows {
				outputBuf[row] = compBuf[bufRow]
			} else {
				outputBuf[row] = compBuf[p.numRows-1]
			}
		}
	}
	outputCol := startCol
	for xIndex := 0; xIndex < usefulWidth; xIndex++ {
		if blkIdx+xIndex >= len(blocks) || outputCol < 0 || outputCol+p.dctCols > len(outputBuf[0]) {
			break
		}
		dec.idct.Block(ci, blocks[blkIdx+xIndex][:], outputBuf, outputCol, dctSize, p.dctCols)
		outputCol += p.dctCols
	}
}

func (dec *Decoder) routeBlocks(blocks []domain.Block, mcuCol int) {
	var plans [domain.MaxCompsInScan]compRowPlan
	n := dec.prepareIMCURowPlans(&plans)
	dec.routeBlocksPlanned(blocks, mcuCol, 0, &plans, n)
}
