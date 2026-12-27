package decoder

import (
	"errors"
	"fmt"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

// ReadCoefficients decodes sequential or progressive entropy data into
// quantized DCT coefficient arrays (mirroring jpeg_read_coefficients).
func (dec *Decoder) ReadCoefficients() ([]CoefficientComponent, error) {
	if err := dec.checkContext(); err != nil {
		return nil, err
	}
	if dec.p.State() != parserStateReady {
		return nil, errBadState
	}
	info := dec.p.FrameInfo()
	if info.Progressive || info.HasMultipleScans {
		out, _, err := dec.readMultiScanCoefficients()
		if err != nil {
			dec.failDecompress()
			return nil, err
		}
		dec.p.SetState(parserStateStopping)
		return out, nil
	}

	if err := dec.resetBudgetForDecode(); err != nil {
		return nil, err
	}
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	if err := dec.p.StartInputPass(); err != nil {
		return nil, err
	}
	if err := dec.prepareScan(); err != nil {
		return nil, err
	}
	if dec.scan.BlocksInMCU <= len(dec.blocksBuf) {
		dec.blocksBuf = [domain.MaxBlocksInMCU]domain.Block{}
		dec.blocks = dec.blocksBuf[:dec.scan.BlocksInMCU]
	} else {
		dec.blocks = make([]domain.Block, dec.scan.BlocksInMCU)
	}

	if err := dec.readScanData(); err != nil {
		dec.failDecompress()
		return nil, err
	}
	defer func() {
		dec.releaseMCU()
		dec.releaseScanData()
	}()
	dec.mcu.Start(dec.scanData)

	out, _, err := dec.allocCoefficientComponents()
	if err != nil {
		dec.failDecompress()
		return nil, err
	}
	for dec.currentIMCURow = 0; dec.currentIMCURow < dec.scan.MCURowsInScan; dec.currentIMCURow++ {
		if err := dec.decodeCoefficientMCURow(out); err != nil {
			dec.failDecompress()
			return nil, err
		}
	}
	dec.allDecoded = true
	dec.p.SetOutputScanline(dec.p.FrameInfo().OutputHeight)
	dec.p.SetState(parserStateStopping)
	return out, nil
}

func (dec *Decoder) readMultiScanCoefficients() ([]CoefficientComponent, int64, error) {
	if dec.p.State() != parserStateReady {
		return nil, 0, errBadState
	}
	if err := dec.resetBudgetForDecode(); err != nil {
		return nil, 0, err
	}
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	if err := dec.p.StartInputPass(); err != nil {
		return nil, 0, err
	}
	dec.p.SetState(parserStatePreload)

	out, coeffBytes, err := dec.allocCoefficientComponents()
	if err != nil {
		dec.p.SetState(parserStateReady)
		return nil, 0, err
	}
	for {
		if err := dec.checkContext(); err != nil {
			dec.mem.release(coeffBytes)
			return nil, 0, err
		}
		if err := dec.decodeScanToCoefficients(out); err != nil {
			dec.mem.release(coeffBytes)
			return nil, 0, err
		}
		dec.tightenMarkerBudget()
		retcode, err := dec.p.ConsumeInput()
		if err != nil {
			dec.mem.release(coeffBytes)
			return nil, 0, err
		}
		if err := dec.syncSavedMarkerBudget(); err != nil {
			dec.mem.release(coeffBytes)
			return nil, 0, err
		}
		switch retcode {
		case parserReachedEOI:
			dec.allDecoded = true
			dec.p.SetOutputScanline(dec.p.FrameInfo().OutputHeight)
			return out, coeffBytes, nil
		case parserReachedSOS:
			continue
		case parserSuspended:
			dec.mem.release(coeffBytes)
			return nil, 0, errSuspension
		default:
			dec.mem.release(coeffBytes)
			return nil, 0, errors.New("jpeg: unexpected marker state after scan")
		}
	}
}

func (dec *Decoder) decodeScanToCoefficients(out []CoefficientComponent) error {
	if err := dec.prepareScan(); err != nil {
		return err
	}
	if err := dec.readScanData(); err != nil {
		return err
	}
	defer func() {
		dec.releaseMCU()
		dec.releaseScanData()
	}()
	if len(dec.blocks) < dec.scan.BlocksInMCU {
		if dec.scan.BlocksInMCU <= len(dec.blocksBuf) {
			dec.blocks = dec.blocksBuf[:dec.scan.BlocksInMCU]
		} else {
			dec.blocks = make([]domain.Block, dec.scan.BlocksInMCU)
		}
	}
	dec.mcu.Start(dec.scanData)
	progressive := dec.p.FrameInfo().Progressive

	// Fast path for single-block progressive scans (all AC scans and single-comp
	// DC scans): decode directly in place into the component coefficient slice.
	// Never used for non-progressive multi-scan streams, which require cleared blocks.
	if progressive && dec.scan.BlocksInMCU == 1 && dec.scan.CompsInScan == 1 {
		comp := &dec.scan.Comps[0]
		if comp.Valid && comp.ComponentIndex >= 0 && comp.ComponentIndex < len(out) &&
			comp.MCUWidth == 1 && comp.MCUHeight == 1 {
			dst := &out[comp.ComponentIndex]
			scratch := dec.blocks[:1]
			widthInBlocks := dst.WidthInBlocks
			heightInBlocks := dst.HeightInBlocks
			mcusPerRow := dec.scan.MCUsPerRow
			for dec.currentIMCURow = 0; dec.currentIMCURow < dec.scan.MCURowsInScan; dec.currentIMCURow++ {
				if err := dec.checkContext(); err != nil {
					return err
				}
				blockY := dec.currentIMCURow
				rowBase := blockY * widthInBlocks
				for mcuCol := 0; mcuCol < mcusPerRow; mcuCol++ {
					if mcuCol&63 == 63 {
						if err := dec.checkContext(); err != nil {
							return err
						}
					}
					if blockY < heightInBlocks && mcuCol < widthInBlocks {
						idx := rowBase + mcuCol
						if err := dec.mcu.DecodeMCU(dst.Blocks[idx : idx+1]); err != nil {
							return err
						}
					} else {
						scratch[0] = domain.Block{}
						if err := dec.mcu.DecodeMCU(scratch); err != nil {
							return err
						}
					}
				}
			}
			return nil
		}
	}

	for dec.currentIMCURow = 0; dec.currentIMCURow < dec.scan.MCURowsInScan; dec.currentIMCURow++ {
		if err := dec.checkContext(); err != nil {
			return err
		}
		for mcuCol := 0; mcuCol < dec.scan.MCUsPerRow; mcuCol++ {
			if mcuCol&63 == 63 {
				if err := dec.checkContext(); err != nil {
					return err
				}
			}
			if err := dec.decodeProgressiveCoefficientMCU(out, mcuCol, progressive); err != nil {
				return err
			}
		}
	}
	return nil
}

func (dec *Decoder) decodeProgressiveCoefficientMCU(out []CoefficientComponent, mcuCol int, progressive bool) error {
	blocks := dec.blocks[:dec.scan.BlocksInMCU]
	if progressive {
		dec.loadCoefficientMCUBlocks(out, blocks, mcuCol)
	} else {
		// Sequential multi-scan decoders assume pre-zeroed blocks; loading
		// prior scan coefficients would pollute zero-run / post-EOB slots if a
		// component appears in multiple sequential scans.
		clear(blocks)
	}
	if err := dec.mcu.DecodeMCU(blocks); err != nil {
		return err
	}
	dec.routeCoefficientBlocks(out, blocks, mcuCol)
	return nil
}

func (dec *Decoder) loadCoefficientMCUBlocks(out []CoefficientComponent, blocks []domain.Block, mcuCol int) {
	clear(blocks)
	blkIdx := 0
	for ci := 0; ci < dec.scan.CompsInScan; ci++ {
		comp := &dec.scan.Comps[ci]
		if !comp.Valid {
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
					blocks[blockIndex] = src.Blocks[blockY*src.WidthInBlocks+blockX]
				}
			}
			blkIdx += comp.MCUWidth
		}
	}
}

func (dec *Decoder) allocCoefficientComponents() ([]CoefficientComponent, int64, error) {
	components := dec.Components()
	out := make([]CoefficientComponent, len(components))
	var reserved int64
	for i, comp := range components {
		blockCount, err := checkedBufferLen(comp.HeightInBlocks, comp.WidthInBlocks)
		if err != nil {
			dec.mem.release(reserved)
			return nil, 0, err
		}
		if blockCount > 0 {
			if blockCount > int(^uint(0)>>1)/(domain.DCTSize2*2) {
				dec.mem.release(reserved)
				return nil, 0, fmt.Errorf("%w: coefficient buffer too large blocks=%d", ErrMemoryLimitExceeded, blockCount)
			}
			need := int64(blockCount * domain.DCTSize2 * 2)
			if err := dec.reserveMemory(need, fmt.Sprintf("component %d coefficients", i)); err != nil {
				dec.mem.release(reserved)
				return nil, 0, err
			}
			reserved += need
		}
		out[i] = CoefficientComponent{
			Component:      comp,
			WidthInBlocks:  comp.WidthInBlocks,
			HeightInBlocks: comp.HeightInBlocks,
			Blocks:         make([]CoefficientBlock, blockCount),
		}
	}
	return out, reserved, nil
}

func (dec *Decoder) decodeCoefficientMCURow(out []CoefficientComponent) error {
	if err := dec.checkContext(); err != nil {
		return err
	}
	for mcuCol := 0; mcuCol < dec.scan.MCUsPerRow; mcuCol++ {
		if mcuCol&63 == 63 {
			if err := dec.checkContext(); err != nil {
				return err
			}
		}
		for i := range dec.blocks {
			dec.blocks[i] = domain.Block{}
		}
		if err := dec.mcu.DecodeMCU(dec.blocks); err != nil {
			return err
		}
		dec.routeCoefficientBlocks(out, dec.blocks, mcuCol)
	}
	return nil
}

func (dec *Decoder) routeCoefficientBlocks(out []CoefficientComponent, blocks []domain.Block, mcuCol int) {
	blkIdx := 0
	for ci := 0; ci < dec.scan.CompsInScan; ci++ {
		comp := &dec.scan.Comps[ci]
		if !comp.Valid || comp.ComponentIndex < 0 || comp.ComponentIndex >= len(out) {
			if comp.Valid {
				blkIdx += comp.MCUBlocks
			}
			continue
		}
		dst := &out[comp.ComponentIndex]
		for yIndex := 0; yIndex < comp.MCUHeight; yIndex++ {
			blockY := dec.currentIMCURow*comp.MCUHeight + yIndex
			for xIndex := 0; xIndex < comp.MCUWidth; xIndex++ {
				blockX := mcuCol*comp.MCUWidth + xIndex
				if blkIdx+xIndex >= len(blocks) {
					continue
				}
				if blockY < dst.HeightInBlocks && blockX < dst.WidthInBlocks {
					dst.Blocks[blockY*dst.WidthInBlocks+blockX] = blocks[blkIdx+xIndex]
				}
			}
			blkIdx += comp.MCUWidth
		}
	}
}
