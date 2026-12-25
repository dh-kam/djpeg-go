package decoder

import "github.com/dh-kam/djpeg-go/internal/domain"

// decodeIMCURow entropy decodes one MCU row and reconstructs it into the
// component planes.
func (dec *Decoder) decodeIMCURow() error {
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
		dec.routeBlocks(dec.blocks, mcuCol)
	}
	return nil
}
