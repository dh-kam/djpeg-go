package decoder

import "github.com/dh-kam/djpeg-go/internal/marker"

// defaultStages is the stage factory wired to the production adapters. The
// stage_*.go files are the only part of the session package that imports the
// adapter packages.
type defaultStages struct{}

var _ stageFactory = defaultStages{}

func (defaultStages) NewMCUDecoder(d *marker.Decompressor) (mcuDecoder, error) {
	return newEntropyDecoder(d)
}
