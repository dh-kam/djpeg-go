package decoder

import (
	"errors"
	"io"
)

// defaultStages is the stage factory wired to the production adapters. The
// stage_*.go files are the only part of the session package that imports the
// adapter packages.
type defaultStages struct{}

var _ stageFactory = defaultStages{}

func (defaultStages) NewParser(r io.Reader) frameParser {
	return newMarkerParser(r)
}

func (defaultStages) NewMCUDecoder(p frameParser) (mcuDecoder, error) {
	mp, ok := p.(markerDecompressorProvider)
	if !ok || mp.markerDecompressor() == nil {
		return nil, errors.New("jpeg: entropy decoder requires marker parser state")
	}
	return newEntropyDecoder(mp.markerDecompressor())
}
