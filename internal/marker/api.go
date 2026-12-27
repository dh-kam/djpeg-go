package marker

import (
	"bufio"
	"context"
	"errors"
	"github.com/dh-kam/djpeg-go/internal/domain"
	"io"
)

// NewDecompressor creates and initializes a new JPEG decompressor.
// Ported from jdapimin.c jpeg_CreateDecompress().
func NewDecompressor() *Decompressor {
	d := &Decompressor{}

	// Zero out table pointers
	for i := 0; i < domain.NumQuantTbls; i++ {
		d.QuantTbls[i] = nil
	}
	for i := 0; i < domain.NumHuffTbls; i++ {
		d.DCHuffTbls[i] = nil
		d.ACHuffTbls[i] = nil
	}

	d.MarkerList = nil

	// Initialize marker reader
	initMarkerReader(d)

	// Initialize input controller
	initInputController(d)

	d.GlobalState = DStateStart

	return d
}

// SetContext installs an optional context checked cooperatively during marker
// scanning. A nil or non-cancellable context clears cancellation checking.
func (d *Decompressor) SetContext(ctx context.Context) {
	if d == nil {
		return
	}
	if ctx == nil || ctx.Done() == nil {
		d.ctx = nil
		return
	}
	d.ctx = ctx
}

func (d *Decompressor) checkContext() error {
	if d == nil || d.ctx == nil {
		return nil
	}
	return d.ctx.Err()
}

func (d *Decompressor) ensureInitialized() error {
	if d == nil || d.marker == nil || d.inputCtl == nil {
		return ErrBadState
	}
	return nil
}

// ReadHeader reads the start of the JPEG datastream.
// It reads as far as the first SOS marker and saves all tables and parameters.
// Returns JPEGHeaderOK on success, JPEGHeaderTablesOnly for tables-only streams.
// Ported from jdapimin.c jpeg_read_header().
func (d *Decompressor) ReadHeader(requireImage bool) (int, error) {
	if err := d.ensureInitialized(); err != nil {
		return JPEGSuspended, err
	}
	if d.GlobalState != DStateStart && d.GlobalState != DStateInHeader {
		return JPEGSuspended, ErrBadState
	}

	retcode, err := d.ConsumeInput()
	if err != nil {
		return retcode, err
	}

	switch retcode {
	case JPEGReachedSOS:
		retcode = JPEGHeaderOK
	case JPEGReachedEOI:
		// Reset to start state. Like libjpeg's jpeg_abort(), this preserves
		// permanent quantization and Huffman tables for abbreviated streams
		// and avoids wedging the decompressor when requireImage is true.
		d.Reset()
		if requireImage {
			return JPEGSuspended, ErrNoImage
		}
		retcode = JPEGHeaderTablesOnly
	}

	return retcode, nil
}

// ConsumeInput consumes data in advance of what the decompressor requires.
// Ported from jdapimin.c jpeg_consume_input().
func (d *Decompressor) ConsumeInput() (int, error) {
	if err := d.ensureInitialized(); err != nil {
		return JPEGSuspended, err
	}
	if err := d.checkContext(); err != nil {
		return JPEGSuspended, err
	}
	var retcode int = JPEGSuspended
	var err error

	switch d.GlobalState {
	case DStateStart:
		// Start-of-datastream actions: reset appropriate modules
		resetInputController(d)
		d.GlobalState = DStateInHeader
		fallthrough

	case DStateInHeader:
		retcode, err = d.inputCtl.ConsumeInput(d)
		if retcode == JPEGReachedSOS {
			// Set up default parameters based on header data
			defaultDecompressParms(d)
			d.GlobalState = DStateReady
		}
		return retcode, err

	case DStateReady:
		return JPEGReachedSOS, nil

	case DStatePreload, DStatePreScan, DStateScanning,
		DStateRawOK, DStateBufImage, DStateBufPost, DStateStopping:
		return d.inputCtl.ConsumeInput(d)

	default:
		return JPEGSuspended, ErrBadState
	}
}

// StartDecompress starts the decompression.
// Ported from jdapistd.c jpeg_start_decompress().
func (d *Decompressor) StartDecompress() error {
	if err := d.ensureInitialized(); err != nil {
		return err
	}
	if d.GlobalState == DStateReady {
		if !d.inputCtl.scan1Started {
			if err := startInputPass(d); err != nil {
				return err
			}
		}
		// First call: initialize master control
		if err := initMasterDecompress(d); err != nil {
			return err
		}
		if d.BufferedImage {
			d.GlobalState = DStateBufImage
			return nil
		}
		d.GlobalState = DStatePreload
	}

	if d.GlobalState == DStatePreload {
		if d.master == nil {
			if err := initMasterDecompress(d); err != nil {
				return err
			}
		}
		// If file has multiple scans, absorb them all
		if d.inputCtl.HasMultipleScans {
			for {
				retcode, err := d.inputCtl.ConsumeInput(d)
				if err != nil {
					if !errors.Is(err, ErrSuspension) {
						d.Reset()
					}
					return err
				}
				if retcode == JPEGSuspended {
					return ErrSuspension
				}
				if retcode == JPEGReachedEOI {
					break
				}
			}
		}
		d.OutputScanNumber = d.InputScanNumber
	} else if d.GlobalState != DStatePreScan {
		return ErrBadState
	}

	// Perform output pass setup
	return d.outputPassSetup()
}

// outputPassSetup sets up for an output pass.
// Ported from jdapistd.c output_pass_setup().
func (d *Decompressor) outputPassSetup() error {
	if d.GlobalState != DStatePreScan {
		// First call: do pass setup
		PrepareForOutputPass(d)
		d.OutputScanline = 0
		d.GlobalState = DStatePreScan
	}

	// Ready for application to drive output pass
	if d.RawDataOut {
		d.GlobalState = DStateRawOK
	} else {
		d.GlobalState = DStateScanning
	}
	return nil
}

// ReadScanlines reads some scanlines of data from the JPEG decompressor.
// Returns the number of scanlines actually read.
// Ported from jdapistd.c jpeg_read_scanlines().
func (d *Decompressor) ReadScanlines(scanlines [][]uint8) (int, error) {
	if d == nil {
		return 0, ErrBadState
	}
	if d.GlobalState != DStateScanning {
		return 0, ErrBadState
	}
	if d.OutputScanline >= d.OutputHeight {
		return 0, nil
	}
	if d.scanlineReader == nil {
		return 0, ErrNotImpl
	}
	return d.scanlineReader(d, scanlines)
}

// SetScanlineReader connects the marker-level API state machine to the full
// scanline output pipeline.
func (d *Decompressor) SetScanlineReader(reader ScanlineReader) {
	if d == nil {
		return
	}
	d.scanlineReader = reader
}

// FinishDecompress finishes JPEG decompression.
// Ported from jdapistd.c jpeg_finish_decompress().
func (d *Decompressor) FinishDecompress() error {
	if err := d.ensureInitialized(); err != nil {
		return err
	}
	if (d.GlobalState == DStateScanning || d.GlobalState == DStateRawOK) && !d.BufferedImage {
		// Terminate final pass of non-buffered mode
		if d.OutputScanline < d.OutputHeight {
			return ErrTooLittleData
		}
		FinishOutputPass(d)
		d.GlobalState = DStateStopping
	} else if d.GlobalState == DStateBufImage {
		d.GlobalState = DStateStopping
	} else if d.GlobalState != DStateStopping {
		return ErrBadState
	}

	// Read until EOI
	for !d.inputCtl.EOIReached {
		retcode, err := d.inputCtl.ConsumeInput(d)
		if err != nil {
			return err
		}
		if retcode == JPEGSuspended {
			return ErrSuspension
		}
	}

	// Final cleanup
	d.Reset()
	return nil
}

// InputComplete returns whether the input file has been fully read.
// Ported from jdapimin.c jpeg_input_complete().
func (d *Decompressor) InputComplete() bool {
	if d == nil || d.inputCtl == nil || d.GlobalState < DStateStart || d.GlobalState > DStateStopping {
		return false
	}
	return d.inputCtl.EOIReached
}

// HasMultipleScans returns whether the image has more than one scan.
// Ported from jdapimin.c jpeg_has_multiple_scans().
func (d *Decompressor) HasMultipleScans() bool {
	if d == nil || d.inputCtl == nil || d.GlobalState < DStateReady || d.GlobalState > DStateStopping {
		return false
	}
	return d.inputCtl.HasMultipleScans
}

// SavedBytes returns the retained marker bytes currently held in MarkerList
// (plus any in-progress saved marker). Transient marker-processor callback
// payloads are capped against MaxMarkerBytes separately and not included here.
func (d *Decompressor) SavedBytes() int64 {
	if d == nil {
		return 0
	}
	return d.savedBytes
}

// ContextErr reports the cancellation error of the configured context, if any.
func (d *Decompressor) ContextErr() error {
	if d == nil {
		return nil
	}
	return d.checkContext()
}

// Reset resets the decompressor to initial state for reuse.
// Ported from jcomapi.c jpeg_abort().
func (d *Decompressor) Reset() {
	if d == nil {
		return
	}
	eoiReached := d.inputCtl != nil && d.inputCtl.EOIReached
	if d.inputCtl != nil {
		resetInputController(d)
		d.inputCtl.EOIReached = eoiReached
	} else if d.marker != nil {
		resetMarkerReader(d)
	}
	d.ImageWidth = 0
	d.ImageHeight = 0
	d.DataPrecision = 0
	d.ProgressiveMode = false
	d.IsBaselineFlag = false
	d.ArithCodeFlag = false
	d.BlockSize = 0
	d.NaturalOrder = nil
	d.LimSe = 0
	d.Ss = 0
	d.Se = 0
	d.Ah = 0
	d.Al = 0
	d.MaxHSampFactor = 0
	d.MaxVSampFactor = 0
	d.MinDCTHScaledSize = 0
	d.MinDCTVScaledSize = 0
	d.TotalIMCURows = 0
	d.CompInfo = nil
	d.NumComponents = 0
	d.CompsInScan = 0
	d.CurCompInfo = [domain.MaxCompsInScan]*ComponentInfo{}
	d.MarkerList = nil
	d.markerTail = nil
	d.savedMarkers = 0
	d.savedBytes = 0
	d.processedBytes = 0
	d.CoefBits = nil
	d.SampleRangeLimit = nil
	d.MCUsPerRow = 0
	d.MCURowsInScan = 0
	d.BlocksInMCU = 0
	d.MCUMembership = [domain.MaxBlocksInMCU]int{}
	// OutputScanline is intentionally preserved across Reset() to match
	// libjpeg jpeg_finish_decompress() semantics (cleared on next output pass).
	d.OutputWidth = 0
	d.OutputHeight = 0
	d.OutColorComponents = 0
	d.OutputComponents = 0
	d.RecOutbufHeight = 0
	d.InputScanNumber = 0
	d.InputIMCURow = 0
	d.OutputScanNumber = 0
	d.OutputIMCURow = 0
	d.UnreadMarker = 0
	d.master = nil
	d.GlobalState = DStateStart
}

// Abort resets state for an aborted decompression operation.
func (d *Decompressor) Abort() {
	if d == nil {
		return
	}
	d.Reset()
	if d.inputCtl != nil {
		d.inputCtl.EOIReached = false
	}
	d.ImageWidth = 0
	d.ImageHeight = 0
	d.NumComponents = 0
	d.JPEGColorSpace = domain.CSUnknown
	d.OutColorSpace = domain.CSUnknown
	d.OutputWidth = 0
	d.OutputHeight = 0
	d.OutColorComponents = 0
	d.OutputComponents = 0
	d.OutputScanline = 0
	d.InputScanNumber = 0
	d.InputIMCURow = 0
	d.OutputScanNumber = 0
	d.OutputIMCURow = 0
	d.DataPrecision = 0
	d.IsBaselineFlag = false
	d.ProgressiveMode = false
	d.ArithCodeFlag = false
	d.RestartInterval = 0
	d.SawJFIFMarker = false
	d.JFIFMajorVersion = 1
	d.JFIFMinorVersion = 1
	d.DensityUnit = 0
	d.XDensity = 1
	d.YDensity = 1
	d.SawAdobeMarker = false
	d.AdobeTransform = 0
	d.ColorTransform = domain.CTNone
	d.CCIR601Sampling = false
	d.BlockSize = 0
	d.NaturalOrder = nil
	d.LimSe = 0
	d.Ss = 0
	d.Se = 0
	d.Ah = 0
	d.Al = 0
	d.BufferedImage = false
	d.RawDataOut = false
	d.ScaleNum = 0
	d.ScaleDenom = 0
	d.DisableChromaIDCTScaling = false
	for i := 0; i < domain.NumArithTbls; i++ {
		d.ArithDCL[i] = 0
		d.ArithDCU[i] = 1
		d.ArithACK[i] = 5
	}
}

// SetSource sets the io.Reader source for JPEG data.
func (d *Decompressor) SetSource(r io.Reader) {
	if d == nil {
		return
	}
	d.Src = r
	d.br, _ = r.(*bufio.Reader)
}

// ReadRestartMarker reads a restart marker. This is a public wrapper
// used by the entropy decoder.
func (d *Decompressor) ReadRestartMarker() error {
	if err := d.ensureInitialized(); err != nil {
		return err
	}
	return readRestartMarker(d)
}

// ResyncToRestart is the default resync method.
func (d *Decompressor) ResyncToRestart(desired int) error {
	if err := d.ensureInitialized(); err != nil {
		return err
	}
	return resyncToRestart(d, desired)
}

// GetQuantTable returns the quantization table at the given index, or nil.
func (d *Decompressor) GetQuantTable(index int) *domain.QuantTable {
	if index < 0 || index >= domain.NumQuantTbls {
		return nil
	}
	return d.QuantTbls[index]
}

// GetHuffTable returns the Huffman table at the given index.
// isDC selects DC (true) or AC (false) tables.
func (d *Decompressor) GetHuffTable(index int, isDC bool) *domain.HuffTable {
	if index < 0 || index >= domain.NumHuffTbls {
		return nil
	}
	if isDC {
		return d.DCHuffTbls[index]
	}
	return d.ACHuffTbls[index]
}

// Component returns a pointer to the component info for the given index,
// or nil if out of range.
func (d *Decompressor) Component(index int) *ComponentInfo {
	if index < 0 || index >= d.NumComponents || index >= len(d.CompInfo) {
		return nil
	}
	return &d.CompInfo[index]
}

// IsProgressive returns true if the image uses progressive encoding.
func (d *Decompressor) IsProgressive() bool {
	return d.ProgressiveMode
}

// IsBaselineJPEG returns true if the image is baseline JPEG.
func (d *Decompressor) IsBaselineJPEG() bool {
	return d.IsBaselineFlag
}

// ValidateHeader performs additional validation after header parsing.
// Returns an error if any required tables are missing for decompression.
func (d *Decompressor) ValidateHeader() error {
	if d == nil {
		return ErrBadState
	}
	if d.NumComponents <= 0 || len(d.CompInfo) < d.NumComponents {
		return ErrEmptyImage
	}
	if d.ImageWidth <= 0 || d.ImageHeight <= 0 {
		return ErrEmptyImage
	}
	if d.DataPrecision != 8 {
		return ErrBadPrecision
	}
	for ci := 0; ci < d.NumComponents; ci++ {
		qt := d.CompInfo[ci].QuantTblNo
		if qt < 0 || qt >= domain.NumQuantTbls {
			return ErrNoQuantTable
		}
		if d.CompInfo[ci].QuantTable == nil && d.QuantTbls[qt] == nil {
			return ErrNoQuantTable
		}
	}
	return nil
}

// ErrUnsupported is a general error for unsupported features.
var ErrUnsupported = errors.New("jpeg: unsupported feature")
