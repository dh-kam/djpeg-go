package decoder

import "github.com/dh-kam/djpeg-go/internal/domain"

// decodeIMCURow entropy decodes one MCU row and reconstructs it into the
// component planes.
func (dec *Decoder) decodeIMCURow() error {
	if err := dec.checkContext(); err != nil {
		return err
	}
	var plans [domain.MaxCompsInScan]compRowPlan
	numScanComps := dec.prepareIMCURowPlans(&plans)
	mcusPerRow := dec.scan.MCUsPerRow

	if fastMCU := dec.fastMCU; fastMCU != nil {
		blocks := dec.blocks
		for mcuCol := 0; mcuCol < mcusPerRow; mcuCol++ {
			if mcuCol&63 == 63 {
				if err := dec.checkContext(); err != nil {
					return err
				}
			}
			dcOnlyMask, err := fastMCU.DecodeMCUFast(blocks, &dec.mcuDirty)
			if err != nil {
				return err
			}
			dec.routeBlocksPlanned(blocks, mcuCol, dcOnlyMask, &plans, numScanComps)
		}
		return nil
	}

	for mcuCol := 0; mcuCol < mcusPerRow; mcuCol++ {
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
		dec.routeBlocksPlanned(dec.blocks, mcuCol, 0, &plans, numScanComps)
	}
	return nil
}
