package decoder

import (
	"errors"
	"fmt"

	"github.com/dh-kam/djpeg-go/internal/domain"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

// ReadCoefficients decodes baseline sequential entropy data into quantized DCT
// coefficient arrays. It mirrors the baseline portion of jpeg_read_coefficients.
func (dec *Decoder) ReadCoefficients() ([]CoefficientComponent, error) {
	d := dec.d
	if d.GlobalState != marker.DStateReady {
		return nil, marker.ErrBadState
	}
	if d.IsProgressive() {
		return dec.readProgressiveCoefficients()
	}

	dec.mem.reset()
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	if err := d.StartInputPass(); err != nil {
		return nil, err
	}
	if err := dec.prepareScan(); err != nil {
		return nil, err
	}
	dec.blocks = make([]domain.Block, d.BlocksInMCU)

	if err := dec.readAllScanData(); err != nil {
		return nil, err
	}
	dec.mcu.Start(dec.scanData)

	out, err := dec.allocCoefficientComponents()
	if err != nil {
		return nil, err
	}
	for dec.currentIMCURow = 0; dec.currentIMCURow < d.MCURowsInScan; dec.currentIMCURow++ {
		if err := dec.decodeCoefficientMCURow(out); err != nil {
			return nil, err
		}
	}
	dec.allDecoded = true
	d.OutputScanline = d.OutputHeight
	return out, nil
}

func (dec *Decoder) readProgressiveCoefficients() ([]CoefficientComponent, error) {
	d := dec.d
	dec.mem.reset()
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	if err := d.StartInputPass(); err != nil {
		return nil, err
	}
	d.GlobalState = marker.DStatePreload

	out, err := dec.allocCoefficientComponents()
	if err != nil {
		return nil, err
	}
	for {
		if err := dec.decodeProgressiveScan(out); err != nil {
			return nil, err
		}
		retcode, err := d.ConsumeInput()
		if err != nil {
			return nil, err
		}
		switch retcode {
		case marker.JPEGReachedEOI:
			dec.allDecoded = true
			d.OutputScanline = d.OutputHeight
			return out, nil
		case marker.JPEGReachedSOS:
			continue
		case marker.JPEGSuspended:
			return nil, marker.ErrSuspension
		default:
			return nil, errors.New("jpeg: unexpected marker state after progressive scan")
		}
	}
}

func (dec *Decoder) decodeProgressiveScan(out []CoefficientComponent) error {
	d := dec.d
	if err := dec.prepareScan(); err != nil {
		return err
	}
	if err := dec.readScanDataToMarker(); err != nil {
		return err
	}
	if len(dec.blocks) < d.BlocksInMCU {
		dec.blocks = make([]domain.Block, d.BlocksInMCU)
	}
	dec.mcu.Start(dec.scanData)

	for dec.currentIMCURow = 0; dec.currentIMCURow < d.MCURowsInScan; dec.currentIMCURow++ {
		for mcuCol := 0; mcuCol < d.MCUsPerRow; mcuCol++ {
			if err := dec.decodeProgressiveCoefficientMCU(out, mcuCol); err != nil {
				return err
			}
		}
	}
	return nil
}

func (dec *Decoder) decodeProgressiveCoefficientMCU(out []CoefficientComponent, mcuCol int) error {
	blocks := dec.blocks[:dec.d.BlocksInMCU]
	dec.loadCoefficientMCUBlocks(out, blocks, mcuCol)
	if err := dec.mcu.DecodeMCU(blocks); err != nil {
		return err
	}
	dec.routeCoefficientBlocks(out, blocks, mcuCol)
	return nil
}

func (dec *Decoder) loadCoefficientMCUBlocks(out []CoefficientComponent, blocks []domain.Block, mcuCol int) {
	d := dec.d
	for i := range blocks {
		blocks[i] = domain.Block{}
	}
	blkIdx := 0
	for ci := 0; ci < d.CompsInScan; ci++ {
		comp := d.CurCompInfo[ci]
		if comp == nil {
			continue
		}
		if comp.ComponentIndex < 0 || comp.ComponentIndex >= len(out) {
			blkIdx += comp.MCUBlocks
			continue
		}
		src := &out[comp.ComponentIndex]
		for yIndex := 0; yIndex < comp.MCUHeight; yIndex++ {
			blockY := dec.currentIMCURow*comp.MCUHeight + yIndex
			for xIndex := 0; xIndex < comp.MCUWidth; xIndex++ {
				blockX := mcuCol*comp.MCUWidth + xIndex
				blockIndex := blkIdx + xIndex
				if blockY < src.HeightInBlocks && blockX < src.WidthInBlocks && blockIndex < len(blocks) {
					copy(blocks[blockIndex][:], src.Blocks[blockY*src.WidthInBlocks+blockX][:])
				}
			}
			blkIdx += comp.MCUWidth
		}
	}
}

func (dec *Decoder) prepareFullImageScanGeometry() {
	d := dec.d
	d.CompsInScan = d.NumComponents
	d.MCUsPerRow = domain.JDivRoundUp(d.ImageWidth, d.MaxHSampFactor*d.BlockSize)
	d.MCURowsInScan = d.TotalIMCURows
	d.BlocksInMCU = 0
	for ci := 0; ci < d.NumComponents; ci++ {
		comp := &d.CompInfo[ci]
		if ci < len(d.CurCompInfo) {
			d.CurCompInfo[ci] = comp
		}
		comp.MCUWidth = comp.HSampFactor
		comp.MCUHeight = comp.VSampFactor
		comp.MCUBlocks = comp.MCUWidth * comp.MCUHeight
		comp.MCUSampleWidth = comp.MCUWidth * comp.DCHScaledSize
		tmp := comp.WidthInBlocks % comp.MCUWidth
		if tmp == 0 {
			tmp = comp.MCUWidth
		}
		comp.LastColWidth = tmp
		tmp = comp.HeightInBlocks % comp.MCUHeight
		if tmp == 0 {
			tmp = comp.MCUHeight
		}
		comp.LastRowHeight = tmp
		for block := 0; block < comp.MCUBlocks && d.BlocksInMCU < len(d.MCUMembership); block++ {
			d.MCUMembership[d.BlocksInMCU] = ci
			d.BlocksInMCU++
		}
	}
}

func (dec *Decoder) allocCoefficientComponents() ([]CoefficientComponent, error) {
	components := dec.Components()
	out := make([]CoefficientComponent, len(components))
	for i, comp := range components {
		blockCount, err := checkedBufferLen(comp.HeightInBlocks, comp.WidthInBlocks)
		if err != nil {
			return nil, err
		}
		if blockCount > 0 {
			if blockCount > int(^uint(0)>>1)/(domain.DCTSize2*2) {
				return nil, fmt.Errorf("%w: coefficient buffer too large blocks=%d", ErrMemoryLimitExceeded, blockCount)
			}
			if err := dec.reserveMemory(int64(blockCount*domain.DCTSize2*2), fmt.Sprintf("component %d coefficients", i)); err != nil {
				return nil, err
			}
		}
		out[i] = CoefficientComponent{
			Component:      comp,
			WidthInBlocks:  comp.WidthInBlocks,
			HeightInBlocks: comp.HeightInBlocks,
			Blocks:         make([]CoefficientBlock, blockCount),
		}
	}
	return out, nil
}

func (dec *Decoder) decodeCoefficientMCURow(out []CoefficientComponent) error {
	for mcuCol := 0; mcuCol < dec.d.MCUsPerRow; mcuCol++ {
		for i := range dec.blocks {
			dec.blocks[i] = domain.Block{}
		}
		_ = dec.mcu.DecodeMCU(dec.blocks)
		dec.routeCoefficientBlocks(out, dec.blocks, mcuCol)
	}
	return nil
}

func (dec *Decoder) routeCoefficientBlocks(out []CoefficientComponent, blocks []domain.Block, mcuCol int) {
	d := dec.d
	blkIdx := 0
	for ci := 0; ci < d.CompsInScan; ci++ {
		comp := d.CurCompInfo[ci]
		dst := &out[comp.ComponentIndex]
		for yIndex := 0; yIndex < comp.MCUHeight; yIndex++ {
			blockY := dec.currentIMCURow*comp.MCUHeight + yIndex
			for xIndex := 0; xIndex < comp.MCUWidth; xIndex++ {
				blockX := mcuCol*comp.MCUWidth + xIndex
				srcBlock := blocks[blkIdx+xIndex]
				if blockY < dst.HeightInBlocks && blockX < dst.WidthInBlocks {
					copy(dst.Blocks[blockY*dst.WidthInBlocks+blockX][:], srcBlock[:])
				}
			}
			blkIdx += comp.MCUWidth
		}
	}
}
