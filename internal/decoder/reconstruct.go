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
	for blockY := 0; blockY < coefficients.HeightInBlocks; blockY++ {
		if err := dec.checkContext(); err != nil {
			return err
		}
		rowOffset := blockY * dctRows
		if rowOffset >= len(compBuf) {
			break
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
			var block domain.Block
			copy(block[:], coefficients.Blocks[blockIndex][:])
			dec.idct.Block(tableIndex, block[:], outputBuf, outputCol, dctRows, dctCols)
		}
	}
	return nil
}

func (dec *Decoder) routeBlocks(blocks []domain.Block, mcuCol int) {
	blkIdx := 0

	for ci := 0; ci < dec.scan.CompsInScan; ci++ {
		comp := &dec.scan.Comps[ci]
		if !comp.Valid {
			continue
		}
		if !comp.ComponentNeeded {
			blkIdx += comp.MCUBlocks
			continue
		}
		if comp.ComponentIndex < 0 || comp.ComponentIndex >= len(dec.componentBuf) {
			blkIdx += comp.MCUBlocks
			continue
		}
		usefulWidth := comp.MCUWidth
		if mcuCol == dec.scan.MCUsPerRow-1 {
			usefulWidth = comp.LastColWidth
		}
		startCol := mcuCol * comp.MCUSampleWidth
		compBuf := dec.componentBuf[comp.ComponentIndex]
		numRows := len(compBuf)
		dctSize := comp.DCVScaledSize
		dctStep := comp.DCHScaledSize
		if numRows == 0 || dctSize <= 0 || dctSize > len(dec.outputBuf) || dctStep <= 0 {
			blkIdx += comp.MCUBlocks
			continue
		}
		stepRows := comp.MCUHeight * dctSize
		rowOffset := dec.currentIMCURow * stepRows
		streaming := dec.streaming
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

		for yIndex := 0; yIndex < comp.MCUHeight; yIndex++ {
			outputBuf := dec.outputBuf[:dctSize]
			if streaming && rowOffset+(yIndex+1)*dctSize <= logicalRows && slotBase+(yIndex+1)*dctSize <= numRows {
				base := slotBase + yIndex*dctSize
				for row := 0; row < dctSize; row++ {
					outputBuf[row] = compBuf[base+row]
				}
			} else {
				for row := 0; row < dctSize; row++ {
					bufRow := rowOffset + yIndex*dctSize + row
					if streaming {
						if bufRow >= logicalRows {
							bufRow = logicalRows - 1
						}
						outputBuf[row] = compBuf[bufRow%numRows]
					} else if bufRow < numRows {
						outputBuf[row] = compBuf[bufRow]
					} else {
						// Replicate the last valid row.
						outputBuf[row] = compBuf[numRows-1]
					}
				}
			}
			outputCol := startCol
			for xIndex := 0; xIndex < usefulWidth; xIndex++ {
				if blkIdx+xIndex >= len(blocks) || outputCol < 0 || outputCol+dctStep > len(outputBuf[0]) {
					break
				}
				dec.idct.Block(ci, blocks[blkIdx+xIndex][:], outputBuf, outputCol, dctSize, dctStep)
				outputCol += dctStep
			}
			blkIdx += comp.MCUWidth
		}
	}
}
