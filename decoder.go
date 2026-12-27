package djpeg

import (
	"fmt"
	"image/color"
	"io"
	"math"
)

// Decoder exposes a low-level scanline-oriented public API without leaking
// internal decoder types.
type Decoder struct {
	dec             engine
	opts            Options
	header          Config
	output          Config
	scaled          *Raster
	scaledNextRow   int
	rawBufferedRows [][]RawComponent
	rawBufferedAll  []RawComponent
	rawBufferedNext int
	quantSource     *Raster
	palette         color.Palette
	headerRead      bool
	internalDone    bool
	started         bool
	finished        bool
	outputPass      bool
	inputScan       int
	outputScan      int
	inputComplete   bool
	cropActive      bool
	cropX           int
	cropWidth       int
}

// NewDecoder creates a decoder for r.
func NewDecoder(r io.Reader, opts ...Option) *Decoder {
	return newDecoderWithOptions(r, collectOptions(opts))
}

func newDecoderWithOptions(r io.Reader, opts Options) *Decoder {
	var eng engine
	if r != nil {
		eng = newEngine(r)
	}
	return &Decoder{
		dec:  eng,
		opts: opts,
	}
}

func (d *Decoder) ensureEngine() error {
	if d == nil || d.dec == nil {
		return fmt.Errorf("%w: decoder has no source reader", ErrInvalidOption)
	}
	return nil
}

// ReadHeader reads JPEG metadata.
func (d *Decoder) ReadHeader() (Config, error) {
	if err := d.ensureEngine(); err != nil {
		return Config{}, err
	}
	if err := d.ensureNotStarted("ReadHeader"); err != nil {
		return Config{}, err
	}
	if err := d.applyOptions(); err != nil {
		return Config{}, err
	}
	if d.headerRead && d.header.Width == 0 {
		if err := d.syncHeaderFromDecoder(); err != nil {
			return Config{}, err
		}
		return d.header, nil
	}
	width, height, inputComponents, inputCS, err := d.dec.ReadHeader()
	if err != nil {
		return Config{}, wrapDecodeError("read header", err)
	}
	d.headerRead = true
	if err := d.applyDecompressionParameters(); err != nil {
		return Config{}, err
	}
	cfg := configFromHeader(width, height, inputComponents, inputCS)
	if err := d.applyOutputColorSpaceToConfig(&cfg); err != nil {
		return Config{}, err
	}
	if err := d.applyScaleToConfig(&cfg); err != nil {
		return Config{}, err
	}
	if err := d.applyQuantizationToConfig(&cfg); err != nil {
		return Config{}, err
	}
	d.populateHeaderMetadata(&cfg)
	d.header = cfg
	return cfg, nil
}

// ReadHeaderRequireImage reads JPEG metadata using libjpeg's require_image flag.
func (d *Decoder) ReadHeaderRequireImage(requireImage bool) (Config, HeaderStatus, error) {
	if err := d.ensureEngine(); err != nil {
		return Config{}, HeaderSuspended, err
	}
	if err := d.ensureNotStarted("ReadHeaderRequireImage"); err != nil {
		return Config{}, HeaderSuspended, err
	}
	if err := d.applyOptions(); err != nil {
		return Config{}, HeaderSuspended, err
	}
	code, err := d.dec.ReadHeaderStatus(requireImage)
	status := HeaderStatus(code)
	if err != nil {
		return Config{}, status, wrapDecodeError("read header", err)
	}
	if status != HeaderOK {
		d.header = Config{}
		return Config{}, status, nil
	}
	d.headerRead = true
	if err := d.syncHeaderFromDecoder(); err != nil {
		return Config{}, status, err
	}
	return d.header, status, nil
}

// ConsumeInput advances JPEG input processing using libjpeg-style return codes.
func (d *Decoder) ConsumeInput() (InputStatus, error) {
	if err := d.ensureEngine(); err != nil {
		return InputSuspended, err
	}
	if err := d.ensureNotStarted("ConsumeInput"); err != nil {
		return InputSuspended, err
	}
	if err := d.applyOptions(); err != nil {
		return InputSuspended, err
	}
	code, err := d.dec.ConsumeInput()
	status := InputStatus(code)
	if err != nil {
		return status, wrapDecodeError("consume input", err)
	}
	if status == InputReachedSOS {
		d.headerRead = true
		if err := d.applyOptions(); err != nil {
			return status, err
		}
		if err := d.syncHeaderFromDecoder(); err != nil {
			return status, err
		}
	}
	return status, nil
}

// Start starts decompression and prepares output scanlines.
func (d *Decoder) Start() error {
	if err := d.ensureEngine(); err != nil {
		return err
	}
	if d.started || d.finished || d.internalDone {
		return fmt.Errorf("%w: StartDecompress has already been called", ErrInvalidOption)
	}
	if d.header.Width == 0 || d.header.Height == 0 {
		if d.headerRead {
			if err := d.applyOptions(); err != nil {
				return err
			}
			if err := d.syncHeaderFromDecoder(); err != nil {
				return err
			}
		} else if _, err := d.ReadHeader(); err != nil {
			return err
		}
	}
	if err := d.applyOptions(); err != nil {
		return err
	}
	return d.startInternal()
}

func (d *Decoder) startInternal() error {
	if err := d.dec.StartDecompress(); err != nil {
		return wrapDecodeError("start decompress", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			d.dec.Abort()
			d.clearPublicState()
		}
	}()

	d.outputPass = !d.opts.BufferedImage
	d.inputScan = d.dec.InputScanNumber()
	if d.inputScan <= 0 {
		d.inputScan = 1
	}
	d.outputScan = d.inputScan
	baseOutput := configFromOutput(d.dec)
	baseOutput.InputComponents = d.header.InputComponents
	if baseOutput.InputColorSpace == ColorSpaceUnknown {
		baseOutput.InputColorSpace = d.header.InputColorSpace
	}
	d.populateHeaderMetadata(&baseOutput)
	d.output = baseOutput
	d.rawBufferedRows = nil
	d.rawBufferedAll = nil
	d.rawBufferedNext = 0
	scaleHandledByDecoder, err := d.scaleHandledByDecoder()
	if err != nil {
		return err
	}
	if !scaleHandledByDecoder {
		if err := d.applyScaleToConfig(&d.output); err != nil {
			return err
		}
	}
	if d.output.Width != baseOutput.Width || d.output.Height != baseOutput.Height {
		scaled, err := d.readAndScaleStartedDecoder(baseOutput, d.output.Width, d.output.Height)
		if err != nil {
			return err
		}
		d.scaled = scaled
		d.scaledNextRow = 0
	}
	if d.quantizationRequested() {
		quantizedOutput := d.output
		if err := d.applyQuantizationToConfig(&quantizedOutput); err != nil {
			return err
		}
		src := d.scaled
		if src == nil {
			var err error
			src, err = d.readAndScaleStartedDecoder(baseOutput, d.output.Width, d.output.Height)
			if err != nil {
				return err
			}
		}
		d.quantSource = src
		quantized, err := d.quantizeRaster(src)
		if err != nil {
			return err
		}
		d.scaled = quantized
		d.scaledNextRow = 0
		d.palette = append(color.Palette(nil), quantized.Palette...)
		quantizedOutput.ActualNumColors = len(d.palette)
		d.output = quantizedOutput
	} else {
		d.quantSource = nil
		d.palette = nil
	}
	if d.opts.BufferedImage && d.opts.RawDataOut {
		if err := d.bufferRawDataOutput(); err != nil {
			return err
		}
	}
	if d.opts.BufferedImage && !d.opts.RawDataOut && d.scaled == nil {
		scaled, err := d.readAndScaleStartedDecoder(baseOutput, d.output.Width, d.output.Height)
		if err != nil {
			return err
		}
		d.scaled = scaled
		d.scaledNextRow = 0
	}
	if d.opts.BufferedImage {
		d.outputPass = false
		if d.internalDone || d.dec.InputComplete() {
			d.inputComplete = true
			d.output.InputComplete = true
		}
	}
	d.started = true
	cleanup = false
	return nil
}

// StartDecompress starts decompression using libjpeg-style naming.
func (d *Decoder) StartDecompress() error {
	return d.Start()
}

// CalcOutputDimensions computes output dimensions without starting output.
func (d *Decoder) CalcOutputDimensions() (Config, error) {
	if err := d.ensureEngine(); err != nil {
		return Config{}, err
	}
	if d.started || d.finished || d.internalDone {
		return d.output, nil
	}
	if d.header.Width == 0 || d.header.Height == 0 {
		if d.headerRead {
			if err := d.applyOptions(); err != nil {
				return Config{}, err
			}
			if err := d.syncHeaderFromDecoder(); err != nil {
				return Config{}, err
			}
		} else if _, err := d.ReadHeader(); err != nil {
			return Config{}, err
		}
	}
	if err := d.applyOptions(); err != nil {
		return Config{}, err
	}
	d.dec.CalcOutputDimensions()
	cfg := configFromOutput(d.dec)
	cfg.InputComponents = d.header.InputComponents
	if cfg.InputColorSpace == ColorSpaceUnknown {
		cfg.InputColorSpace = d.header.InputColorSpace
	}
	if err := d.validateConfiguredConversion(&cfg); err != nil {
		return Config{}, err
	}
	d.populateHeaderMetadata(&cfg)
	scaleHandledByDecoder, err := d.scaleHandledByDecoder()
	if err != nil {
		return Config{}, err
	}
	if !scaleHandledByDecoder {
		if err := d.applyScaleToConfig(&cfg); err != nil {
			return Config{}, err
		}
	}
	if err := d.applyQuantizationToConfig(&cfg); err != nil {
		return Config{}, err
	}
	d.output = cfg
	return cfg, nil
}

// Finish completes decompression.
func (d *Decoder) Finish() error {
	if err := d.ensureEngine(); err != nil {
		return err
	}
	if d.finished {
		return fmt.Errorf("%w: FinishDecompress has already been called", ErrInvalidOption)
	}
	if d.opts.BufferedImage && d.outputPass {
		return fmt.Errorf("%w: FinishOutput must be called before FinishDecompress", ErrInvalidOption)
	}
	if d.internalDone {
		d.finished = true
		d.cropActive = false
		d.cropX = 0
		d.cropWidth = 0
		d.releaseFacadeBuffers()
		return nil
	}
	if d.started && (d.dec.IsProgressive() || d.dec.HasMultipleScans()) && d.dec.InputComplete() {
		d.dec.ReleaseDecodeBuffers()
		d.internalDone = true
		d.finished = true
		d.cropActive = false
		d.cropX = 0
		d.cropWidth = 0
		d.releaseFacadeBuffers()
		return nil
	}
	if err := d.dec.FinishDecompress(); err != nil {
		return wrapDecodeError("finish decompress", err)
	}
	d.internalDone = true
	d.finished = true
	d.cropActive = false
	d.cropX = 0
	d.cropWidth = 0
	d.releaseFacadeBuffers()
	return nil
}

func (d *Decoder) releaseFacadeBuffers() {
	d.scaled = nil
	d.scaledNextRow = 0
	d.quantSource = nil
	d.rawBufferedRows = nil
	d.rawBufferedAll = nil
	d.rawBufferedNext = 0
}

// FinishDecompress completes decompression using libjpeg-style naming.
func (d *Decoder) FinishDecompress() error {
	return d.Finish()
}

// Abort stops the current decompression operation and clears decoder-owned
// output state. It mirrors libjpeg's jpeg_abort_decompress behavior at the
// public facade level.
func (d *Decoder) Abort() {
	if d == nil {
		return
	}
	if d.dec != nil {
		d.dec.Abort()
	}
	d.clearPublicState()
}

// SetSource replaces the JPEG input reader and clears decoder-owned output
// state. It lets a low-level Decoder instance be reused after Abort or Finish
// while preserving its configured Options.
func (d *Decoder) SetSource(r io.Reader) error {
	if d == nil {
		return fmt.Errorf("%w: decoder must not be nil", ErrInvalidOption)
	}
	if r == nil {
		return fmt.Errorf("%w: source reader must not be nil", ErrInvalidOption)
	}
	if d.dec != nil {
		d.dec.Abort()
	}
	d.dec = newEngine(r)
	d.clearPublicState()
	return nil
}

func (d *Decoder) clearPublicState() {
	d.header = Config{}
	d.output = Config{}
	d.scaled = nil
	d.scaledNextRow = 0
	d.rawBufferedRows = nil
	d.rawBufferedAll = nil
	d.rawBufferedNext = 0
	d.quantSource = nil
	d.palette = nil
	d.headerRead = false
	d.internalDone = false
	d.started = false
	d.finished = false
	d.outputPass = false
	d.inputScan = 0
	d.outputScan = 0
	d.inputComplete = false
	d.cropActive = false
	d.cropX = 0
	d.cropWidth = 0
}

func (d *Decoder) ensureNotStarted(name string) error {
	if d == nil {
		return fmt.Errorf("%w: decoder must not be nil", ErrInvalidOption)
	}
	if d.started || d.finished {
		return fmt.Errorf("%w: %s must be called before StartDecompress", ErrInvalidOption, name)
	}
	return nil
}

func rasterByteSize(r *Raster) int64 {
	if r == nil {
		return 0
	}
	return int64(len(r.Pix))
}

func rawComponentsByteSize(comps []RawComponent) int64 {
	var sum int64
	for _, c := range comps {
		sum += int64(len(c.Pix))
	}
	return sum
}

func rawComponentsAllocBytes(comps []RawComponent) int64 {
	var sum int64
	for _, c := range comps {
		sum += int64(cap(c.Pix))
	}
	return sum
}

func (d *Decoder) liveFacadeBytes() int64 {
	if d == nil {
		return 0
	}
	var sum int64
	sum += rasterByteSize(d.scaled)
	if d.quantSource != nil && d.quantSource != d.scaled {
		sum += rasterByteSize(d.quantSource)
	}
	// rawBufferedRows views slice into rawBufferedAll's flat buffers.
	if len(d.rawBufferedAll) > 0 {
		sum += rawComponentsAllocBytes(d.rawBufferedAll)
	} else {
		for _, row := range d.rawBufferedRows {
			sum += rawComponentsByteSize(row)
		}
	}
	return sum
}

// MemoryUsed returns the approximate number of bytes currently held by the
// decoder's internal buffers (saved markers, scan segments, component planes,
// coefficient arrays) and facade-owned buffered rasters.
func (d *Decoder) MemoryUsed() int64 {
	if d == nil {
		return 0
	}
	used := d.liveFacadeBytes()
	if d.dec != nil {
		used += d.dec.MemoryUsed()
	}
	return used
}

func (d *Decoder) checkAdditionalMemory(add int64, purpose string) error {
	if d == nil || d.opts.MaxMemoryBytes <= 0 || add <= 0 {
		return nil
	}
	used := d.liveFacadeBytes()
	if d.dec != nil {
		used += d.dec.MemoryUsed()
	}
	if used > d.opts.MaxMemoryBytes || add > d.opts.MaxMemoryBytes-used {
		return fmt.Errorf("%w: %s needs %d bytes (used %d, limit is %d)",
			ErrMemoryLimit, purpose, add, used, d.opts.MaxMemoryBytes)
	}
	return nil
}

func (d *Decoder) checkAdditionalRasterMemory(width, height int, format PixelFormat, purpose string) error {
	if d == nil || d.opts.MaxMemoryBytes <= 0 {
		return nil
	}
	ch := format.Channels()
	if width <= 0 || height <= 0 || ch <= 0 {
		return nil
	}
	stride := int64(width) * int64(ch)
	if int64(height) > math.MaxInt64/stride {
		return fmt.Errorf("%w: %s dimensions %dx%d overflow memory limit %d", ErrMemoryLimit, purpose, width, height, d.opts.MaxMemoryBytes)
	}
	return d.checkAdditionalMemory(int64(height)*stride, purpose)
}

func (d *Decoder) syncHeaderFromDecoder() error {
	if err := d.applyDecompressionParameters(); err != nil {
		return err
	}
	cfg := configFromHeader(d.dec.ImageWidth(), d.dec.ImageHeight(), d.dec.NumComponents(), d.dec.JPEGColorSpace())
	if err := d.applyOutputColorSpaceToConfig(&cfg); err != nil {
		return err
	}
	if err := d.applyScaleToConfig(&cfg); err != nil {
		return err
	}
	if err := d.applyQuantizationToConfig(&cfg); err != nil {
		return err
	}
	d.populateHeaderMetadata(&cfg)
	d.header = cfg
	return nil
}

func (d *Decoder) populateHeaderMetadata(cfg *Config) {
	cfg.Baseline = d.dec.IsBaseline()
	cfg.Progressive = d.dec.IsProgressive()
	cfg.Arithmetic = d.dec.IsArithmetic()
	cfg.HasMultipleScans = d.dec.HasMultipleScans()
	cfg.InputComplete = d.dec.InputComplete()
	cfg.ImageWidth = d.dec.ImageWidth()
	cfg.ImageHeight = d.dec.ImageHeight()
	cfg.DataPrecision = d.dec.DataPrecision()
	cfg.MaxHSampFactor = d.dec.MaxHSampFactor()
	cfg.MaxVSampFactor = d.dec.MaxVSampFactor()
	cfg.MinDCTHScaledSize = d.dec.MinDCTHScaledSize()
	cfg.MinDCTVScaledSize = d.dec.MinDCTVScaledSize()
	cfg.BlockSize = d.dec.BlockSize()
	cfg.ScaleNum = d.dec.ScaleNum()
	cfg.ScaleDenom = d.dec.ScaleDenom()
	cfg.RawDataOut = d.opts.RawDataOut || d.dec.RawDataOut()
	cfg.BufferedImage = d.opts.BufferedImage
	cfg.OutputGamma = d.dec.OutputGamma()
	cfg.DoBlockSmoothing = d.dec.DoBlockSmoothing()
	cfg.CCIR601Sampling = d.dec.CCIR601Sampling()
	cfg.Scan = convertScanParameters(d.dec.ScanParameters())
	sawJFIF, major, minor, densityUnit, xDensity, yDensity := d.dec.JFIFInfo()
	cfg.SawJFIFMarker = sawJFIF
	cfg.JFIFMajorVersion = major
	cfg.JFIFMinorVersion = minor
	cfg.DensityUnit = densityUnit
	cfg.XDensity = xDensity
	cfg.YDensity = yDensity
	sawAdobe, transform := d.dec.AdobeInfo()
	cfg.SawAdobeMarker = sawAdobe
	cfg.AdobeTransform = transform
}
