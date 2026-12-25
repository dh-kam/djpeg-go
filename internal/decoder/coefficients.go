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
		out, err := dec.readMultiScanCoefficients()
		if err != nil {
			return nil, err
		}
		dec.p.SetState(parserStateStopping)
		return out, nil
	}

	dec.mem.reset()
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	if err := dec.p.StartInputPass(); err != nil {
		return nil, err
	}
	if err := dec.prepareScan(); err != nil {
		return nil, err
	}
	dec.blocks = make([]domain.Block, dec.scan.BlocksInMCU)

	if err := dec.readScanData(); err != nil {
		return nil, err
	}
	defer func() {
		dec.mcu = nil
		dec.releaseScanData()
	}()
	dec.mcu.Start(dec.scanData)

	out, err := dec.allocCoefficientComponents()
	if err != nil {
		return nil, err
	}
	for dec.currentIMCURow = 0; dec.currentIMCURow < dec.scan.MCURowsInScan; dec.currentIMCURow++ {
		if err := dec.decodeCoefficientMCURow(out); err != nil {
			return nil, err
		}
	}
	dec.allDecoded = true
	dec.p.SetOutputScanline(dec.p.FrameInfo().OutputHeight)
	dec.p.SetState(parserStateStopping)
	return out, nil
}

func (dec *Decoder) readMultiScanCoefficients() ([]CoefficientComponent, error) {
	if dec.p.State() != parserStateReady {
		return nil, errBadState
	}
	dec.mem.reset()
	dec.applyInputColorSpaceOverride()
	dec.applyOutputColorSpaceOverride()
	dec.applyColorTransformOverride()
	if err := dec.p.StartInputPass(); err != nil {
		return nil, err
	}
	dec.p.SetState(parserStatePreload)

	out, err := dec.allocCoefficientComponents()
	if err != nil {
		dec.p.SetState(parserStateReady)
		return nil, err
	}
	for {
		if err := dec.checkContext(); err != nil {
			return nil, err
		}
		if err := dec.decodeScanToCoefficients(out); err != nil {
			return nil, err
		}
		retcode, err := dec.p.ConsumeInput()
		if err != nil {
			return nil, err
		}
		switch retcode {
		case parserReachedEOI:
			dec.allDecoded = true
			dec.p.SetOutputScanline(dec.p.FrameInfo().OutputHeight)
			return out, nil
		case parserReachedSOS:
			continue
		case parserSuspended:
			return nil, errSuspension
		default:
			return nil, errors.New("jpeg: unexpected marker state after scan")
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
		dec.mcu = nil
		dec.releaseScanData()
	}()
	if len(dec.blocks) < dec.scan.BlocksInMCU {
		dec.blocks = make([]domain.Block, dec.scan.BlocksInMCU)
	}
	dec.mcu.Start(dec.scanData)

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
			if err := dec.decodeProgressiveCoefficientMCU(out, mcuCol); err != nil {
				return err
			}
		}
	}
	return nil
}

func (dec *Decoder) decodeProgressiveCoefficientMCU(out []CoefficientComponent, mcuCol int) error {
	blocks := dec.blocks[:dec.scan.BlocksInMCU]
	dec.loadCoefficientMCUBlocks(out, blocks, mcuCol)
	if err := dec.mcu.DecodeMCU(blocks); err != nil {
		return err
	}
	dec.routeCoefficientBlocks(out, blocks, mcuCol)
	return nil
}

func (dec *Decoder) loadCoefficientMCUBlocks(out []CoefficientComponent, blocks []domain.Block, mcuCol int) {
	for i := range blocks {
		blocks[i] = domain.Block{}
	}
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
					copy(blocks[blockIndex][:], src.Blocks[blockY*src.WidthInBlocks+blockX][:])
				}
			}
			blkIdx += comp.MCUWidth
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
				srcBlock := blocks[blkIdx+xIndex]
				if blockY < dst.HeightInBlocks && blockX < dst.WidthInBlocks {
					copy(dst.Blocks[blockY*dst.WidthInBlocks+blockX][:], srcBlock[:])
				}
			}
			blkIdx += comp.MCUWidth
		}
	}
}
