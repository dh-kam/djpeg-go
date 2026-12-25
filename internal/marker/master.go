package marker

import "github.com/dh-kam/djpeg-go/internal/domain"

// decompMaster holds private state for the master decompression controller.
// Ported from jdmaster.c my_decomp_master.
type decompMaster struct {
	PassNumber          int
	UsingMergedUpsample bool
	IsDummyPass         bool

	// Saved references to initialized quantizer modules
	// (for color quantization mode switching)
}

// sharedRangeLimit is the read-only sample_range_limit table shared across
// decompressors (jdmaster.c prepare_range_limit_table).
var sharedRangeLimit = func() []uint8 {
	const (
		maxJSample  = 255
		rangeCenter = (maxJSample + 1) / 2 // 128
	)

	// Total table size: entries from -rangeCenter to maxJSample + rangeCenter
	tableSize := 2*(maxJSample+1) + maxJSample + 1
	table := make([]uint8, tableSize)

	offset := rangeCenter
	limit := table[offset:]

	// Main part: limit[x] = x for 0..maxJSample
	for i := 0; i <= maxJSample; i++ {
		limit[i] = uint8(i)
	}

	// End: limit[x] = maxJSample for x > maxJSample
	for i := maxJSample + 1; i <= maxJSample+rangeCenter; i++ {
		limit[i] = maxJSample
	}
	return limit
}()

// prepareRangeLimitTable attaches the sample_range_limit table.
// Ported from jdmaster.c prepare_range_limit_table().
func prepareRangeLimitTable(d *Decompressor) {
	d.SampleRangeLimit = sharedRangeLimit
}

// CalcOutputDimensions computes output image dimensions for full decompression.
// Ported from jdmaster.c jpeg_calc_output_dimensions().
func CalcOutputDimensions(d *Decompressor) {
	// Compute core output dimensions
	coreOutputDimensions(d)

	// Report number of components in selected colorspace
	switch d.OutColorSpace {
	case domain.CSGrayScale:
		d.OutColorComponents = 1
	case domain.CSRGB, domain.CSBGRGB:
		d.OutColorComponents = domain.RGBPixelSize
	default:
		i := 0
		for ci := 0; ci < d.NumComponents && ci < len(d.CompInfo); ci++ {
			if d.CompInfo[ci].ComponentNeeded {
				i++
			}
		}
		d.OutColorComponents = i
	}

	if d.QuantizeColors {
		d.OutputComponents = 1
	} else {
		d.OutputComponents = d.OutColorComponents
	}

	// Recommended output buffer height
	d.RecOutbufHeight = 1
}

// masterSelection selects and initializes decompression modules.
// Ported from jdmaster.c master_selection().
func masterSelection(d *Decompressor) error {
	master := d.master

	// Check precision
	if d.DataPrecision != 8 {
		return ErrBadPrecision
	}

	// Initialize dimensions
	CalcOutputDimensions(d)
	prepareRangeLimitTable(d)

	// Sanity check on image dimensions
	if d.OutputHeight <= 0 || d.OutputWidth <= 0 || d.OutColorComponents <= 0 {
		return ErrEmptyImage
	}

	// Check for width overflow
	samplesPerRow := int64(d.OutputWidth) * int64(d.OutColorComponents)
	if samplesPerRow > 0x7FFFFFFF {
		return ErrWidthOverflow
	}

	// Initialize private state
	master.PassNumber = 0
	master.UsingMergedUpsample = false
	master.IsDummyPass = false

	return nil
}

// initMasterDecompress initializes the master decompression controller.
// Ported from jdmaster.c jinit_master_decompress().
func initMasterDecompress(d *Decompressor) error {
	d.master = &decompMaster{}
	return masterSelection(d)
}

// PrepareForOutputPass sets up for an output pass.
// Ported from jdmaster.c prepare_for_output_pass().
func PrepareForOutputPass(d *Decompressor) {
	master := d.master
	_ = master
	// In the full decompressor this would set up IDCT, entropy, color conversion,
	// upsampling, post-processing, and main controller modules.
	// For our purposes (marker parsing + input control), this is a no-op
	// that can be extended later.
}

// FinishOutputPass finishes up at end of an output pass.
// Ported from jdmaster.c finish_output_pass().
func FinishOutputPass(d *Decompressor) {
	// No-op for now; extended later with full decompressor
}

// defaultDecompressParms sets default decompression parameters.
// Ported from jdapimin.c default_decompress_parms().
func defaultDecompressParms(d *Decompressor) {
	var compIDsBuf [4]int
	var compIDs []int
	if d.NumComponents > 0 && d.NumComponents <= len(compIDsBuf) && d.NumComponents <= len(d.CompInfo) {
		for i := 0; i < d.NumComponents; i++ {
			compIDsBuf[i] = d.CompInfo[i].ComponentID
		}
		compIDs = compIDsBuf[:d.NumComponents]
	}
	d.JPEGColorSpace = domain.InferJPEGColorSpace(compIDs, d.SawJFIFMarker, d.SawAdobeMarker, d.AdobeTransform)
	if out, ok := domain.DefaultOutputColorSpace(d.JPEGColorSpace); ok {
		d.OutColorSpace = out
	} else {
		d.OutColorSpace = domain.CSUnknown
	}

	// Set defaults for other decompression parameters
	blockSize := d.BlockSize
	if blockSize == 0 {
		blockSize = domain.DCTSize
	}
	d.ScaleNum = uint(blockSize)
	d.ScaleDenom = uint(blockSize)
	d.OutputGamma = 1.0
	d.BufferedImage = false
	d.RawDataOut = false
	d.DCTMethod = domain.IDCTISlow
	d.DoFancyUpsampling = true
	d.DoBlockSmoothing = true
	d.QuantizeColors = false
	d.DitherMode = domain.DitherFS
	d.TwoPassQuantize = true
	d.DesiredNumColors = 256
	d.Enable1PassQuant = false
	d.EnableExternalQuant = false
	d.Enable2PassQuant = false
}
