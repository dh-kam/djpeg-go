package decoder

import "github.com/dh-kam/djpeg-go/internal/domain"

// decodeIMCURow entropy decodes one MCU row and reconstructs it into the
// component planes.
func (dec *Decoder) decodeIMCURow() error {
	for mcuCol := 0; mcuCol < dec.d.MCUsPerRow; mcuCol++ {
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
