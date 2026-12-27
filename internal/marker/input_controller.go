package marker

import (
	"math/bits"

	"github.com/dh-kam/djpeg-go/internal/domain"
)

// inputController holds the private state for the input controller.
// Ported from jdinput.c my_input_controller.
type inputController struct {
	// Public fields
	ConsumeInput     func(d *Decompressor) (int, error) // consumes input data
	HasMultipleScans bool
	EOIReached       bool

	// Private fields
	inheaders    int // nonzero until first SOS is reached
	pseudoScans  int
	scan1Started bool
}

// initialSetup is called once, when first SOS marker is reached.
// Ported from jdinput.c initial_setup().
func initialSetup(d *Decompressor) error {
	// Make sure image isn't bigger than we can handle
	if d.ImageHeight > domain.JPEGMaxDimension || d.ImageWidth > domain.JPEGMaxDimension {
		return ErrImageTooBig
	}

	// Only 8-bit sample precision is supported by this 8-bit decoder.
	// Precision outside 8..12 is invalid JPEG; 9..12 is unsupported.
	if d.DataPrecision < 8 || d.DataPrecision > 12 {
		return ErrInvalidPrecision
	}
	if d.DataPrecision != 8 {
		return ErrBadPrecision
	}

	// Check that number of components won't exceed internal array sizes
	if d.NumComponents <= 0 || d.NumComponents > domain.MaxComponents || len(d.CompInfo) < d.NumComponents {
		return ErrComponentCount
	}

	// Compute maximum sampling factors; check factor validity
	d.MaxHSampFactor = 1
	d.MaxVSampFactor = 1
	for ci := 0; ci < d.NumComponents; ci++ {
		compptr := &d.CompInfo[ci]
		if compptr.HSampFactor <= 0 || compptr.HSampFactor > domain.MaxSampFactor ||
			compptr.VSampFactor <= 0 || compptr.VSampFactor > domain.MaxSampFactor {
			return ErrBadSampling
		}
		if compptr.QuantTblNo < 0 || compptr.QuantTblNo >= domain.NumQuantTbls {
			return ErrBadDQTIndex
		}
		if compptr.HSampFactor > d.MaxHSampFactor {
			d.MaxHSampFactor = compptr.HSampFactor
		}
		if compptr.VSampFactor > d.MaxVSampFactor {
			d.MaxVSampFactor = compptr.VSampFactor
		}
	}

	// Derive block_size, natural_order, and lim_Se
	if d.IsBaselineFlag || (d.ProgressiveMode && d.CompsInScan > 0) {
		// no pseudo SOS marker
		d.BlockSize = domain.DCTSize
		d.NaturalOrder = domain.NaturalOrder
		d.LimSe = domain.DCTSize2 - 1
	} else {
		switch d.Se {
		case 1*1 - 1:
			d.BlockSize = 1
			d.NaturalOrder = domain.NaturalOrder
			d.LimSe = d.Se
		case 2*2 - 1:
			d.BlockSize = 2
			d.NaturalOrder = domain.NaturalOrder2
			d.LimSe = d.Se
		case 3*3 - 1:
			d.BlockSize = 3
			d.NaturalOrder = domain.NaturalOrder3
			d.LimSe = d.Se
		case 4*4 - 1:
			d.BlockSize = 4
			d.NaturalOrder = domain.NaturalOrder4
			d.LimSe = d.Se
		case 5*5 - 1:
			d.BlockSize = 5
			d.NaturalOrder = domain.NaturalOrder5
			d.LimSe = d.Se
		case 6*6 - 1:
			d.BlockSize = 6
			d.NaturalOrder = domain.NaturalOrder6
			d.LimSe = d.Se
		case 7*7 - 1:
			d.BlockSize = 7
			d.NaturalOrder = domain.NaturalOrder7
			d.LimSe = d.Se
		case 8*8 - 1:
			d.BlockSize = 8
			d.NaturalOrder = domain.NaturalOrder
			d.LimSe = domain.DCTSize2 - 1
		case 9*9 - 1:
			d.BlockSize = 9
			d.NaturalOrder = domain.NaturalOrder
			d.LimSe = domain.DCTSize2 - 1
		case 10*10 - 1:
			d.BlockSize = 10
			d.NaturalOrder = domain.NaturalOrder
			d.LimSe = domain.DCTSize2 - 1
		case 11*11 - 1:
			d.BlockSize = 11
			d.NaturalOrder = domain.NaturalOrder
			d.LimSe = domain.DCTSize2 - 1
		case 12*12 - 1:
			d.BlockSize = 12
			d.NaturalOrder = domain.NaturalOrder
			d.LimSe = domain.DCTSize2 - 1
		case 13*13 - 1:
			d.BlockSize = 13
			d.NaturalOrder = domain.NaturalOrder
			d.LimSe = domain.DCTSize2 - 1
		case 14*14 - 1:
			d.BlockSize = 14
			d.NaturalOrder = domain.NaturalOrder
			d.LimSe = domain.DCTSize2 - 1
		case 15*15 - 1:
			d.BlockSize = 15
			d.NaturalOrder = domain.NaturalOrder
			d.LimSe = domain.DCTSize2 - 1
		case 16*16 - 1:
			d.BlockSize = 16
			d.NaturalOrder = domain.NaturalOrder
			d.LimSe = domain.DCTSize2 - 1
		default:
			return ErrBadProgression
		}
	}

	if d.BlockSize != domain.DCTSize {
		return ErrUnsupported
	}

	// Initialize DCT scaled sizes to block_size
	d.MinDCTHScaledSize = d.BlockSize
	d.MinDCTVScaledSize = d.BlockSize

	// Compute dimensions of components
	for ci := 0; ci < d.NumComponents; ci++ {
		compptr := &d.CompInfo[ci]
		compptr.DCHScaledSize = d.BlockSize
		compptr.DCVScaledSize = d.BlockSize

		// Size in DCT blocks
		compptr.WidthInBlocks = domain.JDivRoundUp(
			d.ImageWidth*compptr.HSampFactor,
			d.MaxHSampFactor*d.BlockSize,
		)
		compptr.HeightInBlocks = domain.JDivRoundUp(
			d.ImageHeight*compptr.VSampFactor,
			d.MaxVSampFactor*d.BlockSize,
		)

		// Size in samples
		compptr.DownsampledWidth = domain.JDivRoundUp(
			d.ImageWidth*compptr.HSampFactor,
			d.MaxHSampFactor,
		)
		compptr.DownsampledHeight = domain.JDivRoundUp(
			d.ImageHeight*compptr.VSampFactor,
			d.MaxVSampFactor,
		)

		// Mark component needed
		compptr.ComponentNeeded = true
		// Mark no quantization table yet saved
		compptr.QuantTable = nil
	}

	// Compute number of fully interleaved MCU rows
	d.TotalIMCURows = domain.JDivRoundUp(
		d.ImageHeight,
		d.MaxVSampFactor*d.BlockSize,
	)

	// Decide whether file contains multiple scans
	if d.CompsInScan < d.NumComponents || d.ProgressiveMode {
		d.inputCtl.HasMultipleScans = true
	} else {
		d.inputCtl.HasMultipleScans = false
	}

	// Initialize progressive coefficient bit tracking (-1 = not yet received).
	if d.ProgressiveMode {
		d.CoefBits = make([][]int, d.NumComponents)
		for ci := 0; ci < d.NumComponents; ci++ {
			bits := make([]int, domain.DCTSize2)
			for i := range bits {
				bits[i] = -1
			}
			d.CoefBits[ci] = bits
		}
	}

	return nil
}

// perScanSetup does computations needed before processing a JPEG scan.
// Ported from jdinput.c per_scan_setup().
func perScanSetup(d *Decompressor) error {
	if d.InputScanNumber > MaxScansInStream {
		return ErrTooManyScans
	}
	if d.CompsInScan <= 0 || d.CompsInScan > domain.MaxCompsInScan {
		return ErrComponentCount
	}
	for ci := 0; ci < d.CompsInScan; ci++ {
		compptr := d.CurCompInfo[ci]
		if compptr == nil {
			return ErrBadComponentID
		}
		if compptr.HSampFactor <= 0 || compptr.HSampFactor > domain.MaxSampFactor ||
			compptr.VSampFactor <= 0 || compptr.VSampFactor > domain.MaxSampFactor {
			return ErrBadSampling
		}
	}

	if d.ProgressiveMode {
		if err := validateProgressiveScan(d); err != nil {
			return err
		}
	} else if d.Ss != 0 || d.Se != d.LimSe || d.Ah != 0 || d.Al != 0 {
		return ErrBadProgression
	}

	if d.CompsInScan == 1 {
		// Noninterleaved (single-component) scan
		compptr := d.CurCompInfo[0]

		// Overall image size in MCUs
		d.MCUsPerRow = compptr.WidthInBlocks
		d.MCURowsInScan = compptr.HeightInBlocks

		// For noninterleaved scan, always one block per MCU
		compptr.MCUWidth = 1
		compptr.MCUHeight = 1
		compptr.MCUBlocks = 1
		compptr.MCUSampleWidth = compptr.DCHScaledSize
		compptr.LastColWidth = 1

		// For noninterleaved scans, last_row_height = number of block rows
		// present in the last iMCU row
		tmp := compptr.HeightInBlocks % compptr.VSampFactor
		if tmp == 0 {
			tmp = compptr.VSampFactor
		}
		compptr.LastRowHeight = tmp

		// Prepare array describing MCU composition
		d.BlocksInMCU = 1
		d.MCUMembership[0] = 0
	} else {
		// Interleaved (multi-component) scan
		if d.CompsInScan <= 0 || d.CompsInScan > domain.MaxCompsInScan {
			return ErrComponentCount
		}

		// Overall image size in MCUs
		d.MCUsPerRow = domain.JDivRoundUp(
			d.ImageWidth,
			d.MaxHSampFactor*d.BlockSize,
		)
		d.MCURowsInScan = d.TotalIMCURows

		d.BlocksInMCU = 0

		for ci := 0; ci < d.CompsInScan; ci++ {
			compptr := d.CurCompInfo[ci]

			compptr.MCUWidth = compptr.HSampFactor
			compptr.MCUHeight = compptr.VSampFactor
			compptr.MCUBlocks = compptr.MCUWidth * compptr.MCUHeight
			compptr.MCUSampleWidth = compptr.MCUWidth * compptr.DCHScaledSize

			// Figure number of non-dummy blocks in last MCU column & row
			tmp := compptr.WidthInBlocks % compptr.MCUWidth
			if tmp == 0 {
				tmp = compptr.MCUWidth
			}
			compptr.LastColWidth = tmp

			tmp = compptr.HeightInBlocks % compptr.MCUHeight
			if tmp == 0 {
				tmp = compptr.MCUHeight
			}
			compptr.LastRowHeight = tmp

			// Prepare array describing MCU composition
			mcublks := compptr.MCUBlocks
			if d.BlocksInMCU+mcublks > domain.MaxBlocksInMCU {
				return ErrBadMCUSize
			}
			for mcublks > 0 {
				d.MCUMembership[d.BlocksInMCU] = ci
				d.BlocksInMCU++
				mcublks--
			}
		}
	}

	return nil
}

// validateProgressiveScan verifies SOS spectral selection and successive
// approximation parameters (jdhuff.c / jdarith.c) and updates d.CoefBits.
func validateProgressiveScan(d *Decompressor) error {
	limSe := d.LimSe
	if limSe <= 0 || limSe >= domain.DCTSize2 {
		limSe = domain.DCTSize2 - 1
	}
	if d.Ss < 0 || d.Se < 0 || d.Ah < 0 || d.Al < 0 || d.Al > 13 || d.Ah > 13 {
		return ErrBadProgression
	}
	if d.Ss == 0 {
		if d.Se != 0 {
			return ErrBadProgression
		}
	} else {
		if d.Se < d.Ss || d.Se > limSe || d.CompsInScan != 1 {
			return ErrBadProgression
		}
	}
	if d.Ah != 0 && d.Ah-1 != d.Al {
		return ErrBadProgression
	}
	for ci := 0; ci < d.CompsInScan; ci++ {
		cidx := d.CurCompInfo[ci].ComponentIndex
		if cidx >= 0 && cidx < len(d.CoefBits) {
			bits := d.CoefBits[cidx]
			for k := d.Ss; k <= d.Se && k < len(bits); k++ {
				if d.Ah == 0 {
					if bits[k] >= 0 {
						return ErrBadProgression
					}
				} else {
					if bits[k] != d.Ah {
						return ErrBadProgression
					}
				}
			}
		}
	}
	for ci := 0; ci < d.CompsInScan; ci++ {
		cidx := d.CurCompInfo[ci].ComponentIndex
		if cidx >= 0 && cidx < len(d.CoefBits) {
			bits := d.CoefBits[cidx]
			for k := d.Ss; k <= d.Se && k < len(bits); k++ {
				bits[k] = d.Al
			}
		}
	}
	return nil
}

// latchQuantTables saves a copy of the Q-table referenced by each component.
// Ported from jdinput.c latch_quant_tables().
func latchQuantTables(d *Decompressor) error {
	for ci := 0; ci < d.CompsInScan; ci++ {
		compptr := d.CurCompInfo[ci]
		// No work if we already saved Q-table for this component
		if compptr.QuantTable != nil {
			continue
		}
		qtblno := compptr.QuantTblNo
		if qtblno < 0 || qtblno >= domain.NumQuantTbls || d.QuantTbls[qtblno] == nil {
			return ErrNoQuantTable
		}
		// Save away the quantization table inline on the component.
		compptr.latchedQuant = *d.QuantTbls[qtblno]
		compptr.QuantTable = &compptr.latchedQuant
	}
	return nil
}

// consumeMarkers reads JPEG markers before, between, or after compressed-data scans.
// Returns JPEGReachedSOS, JPEGReachedEOI, JPEGSuspended, or an error.
// Ported from jdinput.c consume_markers().
func consumeMarkers(d *Decompressor) (int, error) {
	ic := d.inputCtl

	if ic.EOIReached {
		return JPEGReachedEOI, nil
	}

	for {
		val, err := readMarkers(d)
		if err != nil {
			return JPEGSuspended, err
		}

		switch val {
		case JPEGReachedSOS:
			if d.InputScanNumber > MaxScansInStream {
				return JPEGSuspended, ErrTooManyScans
			}
			isPseudo := d.marker.lastSOSWasPseudo || d.CompsInScan == 0
			if ic.inheaders != 0 { // 1st SOS
				if ic.inheaders == 1 {
					if err := initialSetup(d); err != nil {
						return JPEGSuspended, err
					}
				}
				if isPseudo { // pseudo SOS marker
					ic.pseudoScans++
					if ic.pseudoScans > MaxScansInStream {
						return JPEGSuspended, ErrTooManyScans
					}
					ic.inheaders = 2
					continue
				}
				ic.inheaders = 0
			} else { // 2nd or later SOS marker
				if !ic.HasMultipleScans {
					return JPEGSuspended, ErrEOIExpected
				}
				if isPseudo { // unexpected pseudo SOS marker
					ic.pseudoScans++
					if ic.pseudoScans > MaxScansInStream {
						return JPEGSuspended, ErrTooManyScans
					}
					continue
				}
				// Start the input pass for this scan
				if err := startInputPass(d); err != nil {
					return JPEGSuspended, err
				}
			}
			return val, nil

		case JPEGReachedEOI:
			ic.EOIReached = true
			if ic.inheaders != 0 {
				// Tables-only datastream
				if d.marker.SawSOF {
					return JPEGSuspended, ErrSOFNoSOS
				}
			} else {
				if d.OutputScanNumber > d.InputScanNumber {
					d.OutputScanNumber = d.InputScanNumber
				}
			}
			return val, nil

		default:
			return val, nil
		}
	}
}

// startInputPass initializes the input modules to read a scan.
// Ported from jdinput.c start_input_pass().
func startInputPass(d *Decompressor) error {
	if err := d.ensureInitialized(); err != nil {
		return err
	}
	if d.GlobalState < DStateReady || d.inputCtl.inheaders != 0 || d.BlockSize <= 0 {
		return ErrBadState
	}
	if err := perScanSetup(d); err != nil {
		return err
	}
	if err := latchQuantTables(d); err != nil {
		return err
	}
	d.inputCtl.scan1Started = true
	// Entropy and coefficient pass setup is connected by internal/decoder,
	// which owns scan data buffering and output construction.
	return nil
}

// StartInputPass is the exported version of startInputPass.
// It initializes per-scan data structures (MCU layout, quantization tables).
func (d *Decompressor) StartInputPass() error {
	return startInputPass(d)
}

// resetInputController resets state to begin a fresh datastream.
// Ported from jdinput.c reset_input_controller().
func resetInputController(d *Decompressor) {
	ic := d.inputCtl
	ic.ConsumeInput = consumeMarkers
	ic.HasMultipleScans = false
	ic.EOIReached = false
	ic.inheaders = 1
	ic.pseudoScans = 0
	ic.scan1Started = false

	// Reset marker reader state
	if d.marker != nil {
		resetMarkerReader(d)
	}

	// Reset progression state
	d.CoefBits = nil
}

// initInputController initializes the input controller module.
// Ported from jdinput.c jinit_input_controller().
func initInputController(d *Decompressor) {
	d.inputCtlStorage = inputController{}
	ic := &d.inputCtlStorage
	d.inputCtl = ic

	// Initialize method pointers
	ic.ConsumeInput = consumeMarkers
	ic.HasMultipleScans = false
	ic.EOIReached = false
	ic.inheaders = 1
}

// coreOutputDimensions computes output image dimensions and related values.
// Ported from jdinput.c jpeg_core_output_dimensions().
func coreOutputDimensions(d *Decompressor) {
	// Handle scaling by scale_num/scale_denom relative to block_size
	blockSize := d.BlockSize
	if blockSize <= 0 {
		blockSize = domain.DCTSize
	}
	scaleNum := uint64(d.ScaleNum)
	scaleDenom := uint64(d.ScaleDenom)
	bs64 := uint64(blockSize)

	var scale int
	if scaleNum == 0 || scaleDenom == 0 {
		scale = blockSize
	} else {
		// Compare scaleNum/scaleDenom against s/blockSize using exact 128-bit
		// multiplication so large ratios match djpeg.Options.scaleSize.
		const maxScale = 16
		lhsHi, lhsLo := bits.Mul64(scaleNum, bs64)
		matched := false
		for s := 1; s <= maxScale; s++ {
			rhsHi, rhsLo := bits.Mul64(scaleDenom, uint64(s))
			if lhsHi < rhsHi || (lhsHi == rhsHi && lhsLo <= rhsLo) {
				scale = s
				matched = true
				break
			}
		}
		if !matched {
			scale = maxScale
		}
	}

	d.OutputWidth = domain.JDivRoundUp(d.ImageWidth*scale, blockSize)
	d.OutputHeight = domain.JDivRoundUp(d.ImageHeight*scale, blockSize)
	d.MinDCTHScaledSize = scale
	d.MinDCTVScaledSize = scale

	// Recompute per-component IDCT scaling. IJG 9f scales chroma up in
	// the IDCT when fancy upsampling is enabled so the upsampler can often
	// run at 1:1.
	for ci := 0; ci < d.NumComponents && ci < len(d.CompInfo); ci++ {
		compptr := &d.CompInfo[ci]
		if compptr.HSampFactor <= 0 || compptr.HSampFactor > domain.MaxSampFactor ||
			compptr.VSampFactor <= 0 || compptr.VSampFactor > domain.MaxSampFactor {
			continue
		}
		hSize := 1
		if !d.RawDataOut && d.MaxHSampFactor > 0 {
			threshold := domain.DCTSize / 2
			if d.DoFancyUpsampling && !d.DisableChromaIDCTScaling {
				threshold = domain.DCTSize
			}
			for d.MinDCTHScaledSize*hSize <= threshold &&
				d.MaxHSampFactor%(compptr.HSampFactor*hSize*2) == 0 {
				hSize *= 2
			}
		}
		compptr.DCHScaledSize = d.MinDCTHScaledSize * hSize

		vSize := 1
		if !d.RawDataOut && d.MaxVSampFactor > 0 {
			threshold := domain.DCTSize / 2
			if d.DoFancyUpsampling && !d.DisableChromaIDCTScaling {
				threshold = domain.DCTSize
			}
			for d.MinDCTVScaledSize*vSize <= threshold &&
				d.MaxVSampFactor%(compptr.VSampFactor*vSize*2) == 0 {
				vSize *= 2
			}
		}
		compptr.DCVScaledSize = d.MinDCTVScaledSize * vSize

		if compptr.DCHScaledSize > compptr.DCVScaledSize*2 {
			compptr.DCHScaledSize = compptr.DCVScaledSize * 2
		} else if compptr.DCVScaledSize > compptr.DCHScaledSize*2 {
			compptr.DCVScaledSize = compptr.DCHScaledSize * 2
		}

		compptr.MCUSampleWidth = compptr.MCUWidth * compptr.DCHScaledSize
		if d.MaxHSampFactor > 0 {
			compptr.DownsampledWidth = domain.JDivRoundUp(
				d.ImageWidth*compptr.HSampFactor*compptr.DCHScaledSize,
				d.MaxHSampFactor*blockSize,
			)
		}
		if d.MaxVSampFactor > 0 {
			compptr.DownsampledHeight = domain.JDivRoundUp(
				d.ImageHeight*compptr.VSampFactor*compptr.DCVScaledSize,
				d.MaxVSampFactor*blockSize,
			)
		}
	}
}
