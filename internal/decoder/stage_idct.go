package decoder

import (
	"github.com/dh-kam/djpeg-go/internal/domain"
	"github.com/dh-kam/djpeg-go/internal/idct"
)

func (defaultStages) NewTransformer(method domain.IDCTMethod, quant [][domain.DCTSize2]int32) blockTransformer {
	return idct.NewDispatcher(method, quant)
}
