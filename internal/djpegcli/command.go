// Package djpegcli implements the djpeg command-line interface.
package djpegcli

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"os"
	"runtime/pprof"
	"strconv"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/internal/output"
	"github.com/spf13/cobra"
)

// Build metadata is set by release builds through -ldflags.
var (
	Version         = "dev"
	Commit          = "unknown"
	Date            = "unknown"
	UpstreamVersion = "9f"
)

// Options holds the parsed command-line options.
type Options struct {
	OutFile          string
	Verbose          bool
	Debug            bool
	Grayscale        bool
	ForceRGB         bool
	NumColors        int
	Fast             bool
	NoSmooth         bool
	OnePass          bool
	DctMethod        string
	DitherMode       string
	MapFile          string
	MaxMemory        string
	Scale            string
	InputColorSpace  string
	OutputColorSpace string
	ColorTransform   string
	Compatibility    string
	TurboFancy       bool
	CPUProfile       string

	FmtPPM   bool
	FmtPNM   bool
	FmtBMP   bool
	FmtOS2   bool
	FmtGIF   bool
	FmtGIF0  bool
	FmtTarga bool
	FmtRLE   bool

	Format    output.Format
	InputFile string
	Stderr    io.Writer
}

type formatFlagValue struct {
	target *output.Format
	flag   *bool
	format output.Format
}

func (f *formatFlagValue) String() string {
	if f.flag != nil && *f.flag {
		return "true"
	}
	return "false"
}

func (f *formatFlagValue) Set(s string) error {
	v, err := strconv.ParseBool(s)
	if err != nil {
		return err
	}
	*f.flag = v
	if v {
		*f.target = f.format
	}
	return nil
}

func (f *formatFlagValue) Type() string { return "bool" }

// lazyOutFile defers os.Create until the first output byte is written so failed
// option validation or invalid JPEG inputs do not create or truncate OutFile.
type lazyOutFile struct {
	path string
	file *os.File
}

func (l *lazyOutFile) Write(p []byte) (int, error) {
	if l.file == nil {
		f, err := os.Create(l.path)
		if err != nil {
			return 0, fmt.Errorf("can't open %s: %w", l.path, err)
		}
		l.file = f
	}
	return l.file.Write(p)
}

func (l *lazyOutFile) Close() error {
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

// VersionString returns the CLI version shown by --version.
func VersionString() string {
	version := Version
	if version == "dev" {
		version = djpeg.Version()
	}
	return fmt.Sprintf("djpeg-go %s (commit %s, built %s, based on IJG libjpeg %s)", version, Commit, Date, UpstreamVersion)
}

// NewRootCommand creates the djpeg root command.
func NewRootCommand() *cobra.Command {
	opts := &Options{
		Format: output.FormatPPM,
	}

	cmd := &cobra.Command{
		Use:           "djpeg [options] [inputfile]",
		Short:         "djpeg decodes JPEG images to various output formats.",
		Version:       VersionString(),
		SilenceUsage:  true,
		SilenceErrors: true,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			if opts.Debug {
				opts.Verbose = true
			}
			if opts.Format == "" {
				opts.Format = output.FormatPPM
			}
			if len(args) > 1 {
				_ = cmd.Usage()
				return fmt.Errorf("only one input file allowed")
			}
			if len(args) == 1 {
				opts.InputFile = args[0]
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			stopProfile, err := startCPUProfile(opts.CPUProfile)
			if err != nil {
				return err
			}
			defer stopProfile()

			opts.Stderr = cmd.ErrOrStderr()

			// Open input file or stdin
			var input io.Reader
			var inputFile *os.File
			if opts.InputFile != "" {
				f, err := os.Open(opts.InputFile)
				if err != nil {
					return fmt.Errorf("can't open %s: %w", opts.InputFile, err)
				}
				input = f
				inputFile = f
				defer inputFile.Close()
			} else {
				input = cmd.InOrStdin()
			}

			// Refuse to overwrite the input file in place.
			if inputFile != nil && opts.OutFile != "" {
				if inInfo, err := inputFile.Stat(); err == nil {
					if outInfo, err := os.Stat(opts.OutFile); err == nil && os.SameFile(inInfo, outInfo) {
						return fmt.Errorf("%w: output file %s must not be the same as input file %s", djpeg.ErrInvalidOption, opts.OutFile, opts.InputFile)
					}
				}
			}

			// Open output lazily for files so errors never truncate existing files.
			var outWriter io.Writer
			var outCloser io.Closer
			if opts.OutFile != "" {
				lf := &lazyOutFile{path: opts.OutFile}
				outWriter = lf
				outCloser = lf
			} else {
				outWriter = cmd.OutOrStdout()
			}

			// Buffer output for performance
			bufOut := bufio.NewWriter(outWriter)
			if err := Decompress(input, bufOut, opts); err != nil {
				if outCloser != nil {
					_ = outCloser.Close()
				}
				return err
			}
			if err := bufOut.Flush(); err != nil {
				if outCloser != nil {
					_ = outCloser.Close()
				}
				return fmt.Errorf("flushing output: %w", err)
			}
			if outCloser != nil {
				if err := outCloser.Close(); err != nil {
					return fmt.Errorf("closing output %s: %w", opts.OutFile, err)
				}
			}
			return nil
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&opts.OutFile, "outfile", "", "Write output to NAME")
	flags.BoolVar(&opts.Verbose, "verbose", false, "Verbose output")
	flags.BoolVar(&opts.Debug, "debug", false, "Emit debug output")
	flags.BoolVar(&opts.Grayscale, "grayscale", false, "Force grayscale output")
	flags.BoolVar(&opts.ForceRGB, "rgb", false, "Force RGB output")
	flags.IntVar(&opts.NumColors, "colors", 0, "Reduce image to no more than N colors")
	flags.BoolVar(&opts.Fast, "fast", false, "Fast, low-quality processing")
	flags.BoolVar(&opts.NoSmooth, "nosmooth", false, "Don't use high-quality upsampling")
	flags.BoolVar(&opts.OnePass, "onepass", false, "Use 1-pass quantization")
	flags.StringVar(&opts.DctMethod, "dct", "", "IDCT method: int, fast, float")
	flags.StringVar(&opts.DitherMode, "dither", "", "Dithering: fs, none, ordered")
	flags.StringVar(&opts.MapFile, "map", "", "Map to colors from a GIF/PPM file")
	flags.StringVar(&opts.MaxMemory, "maxmemory", "", "Maximum memory (KB or MB with m)")
	flags.StringVar(&opts.Scale, "scale", "", "Scale output image by fraction M/N")
	flags.StringVar(&opts.InputColorSpace, "input-colorspace", "auto", "Interpret JPEG samples as auto, grayscale, rgb, ycbcr, cmyk, ycck, big-gamut-rgb, or big-gamut-ycbcr")
	flags.StringVar(&opts.OutputColorSpace, "output-colorspace", "auto", "Force output samples as auto, grayscale, rgb, ycbcr, cmyk, ycck, big-gamut-rgb, or big-gamut-ycbcr")
	flags.StringVar(&opts.ColorTransform, "color-transform", "auto", "Inverse color transform: auto, none, subtract-green")
	flags.StringVar(&opts.Compatibility, "compatibility", "default", "Compatibility profile: default, ijg9, libjpeg-turbo, poppler-pdf")
	flags.BoolVar(&opts.TurboFancy, "turbo-fancy", false, "Deprecated alias for --compatibility poppler-pdf")
	flags.StringVar(&opts.CPUProfile, "cpuprofile", "", "Write CPU profile to FILE")

	registerFormat := func(name string, flag *bool, format output.Format, usage string) {
		flags.Var(&formatFlagValue{target: &opts.Format, flag: flag, format: format}, name, usage)
		flags.Lookup(name).NoOptDefVal = "true"
	}
	registerFormat("ppm", &opts.FmtPPM, output.FormatPPM, "Output PPM/PGM format")
	registerFormat("pnm", &opts.FmtPNM, output.FormatPPM, "Output PPM/PGM format")
	registerFormat("bmp", &opts.FmtBMP, output.FormatBMP, "Output BMP format")
	registerFormat("os2", &opts.FmtOS2, output.FormatBMPOS2, "Output OS/2 BMP format")
	registerFormat("gif", &opts.FmtGIF, output.FormatGIF, "Output GIF format")
	registerFormat("gif0", &opts.FmtGIF0, output.FormatGIF0, "Output uncompressed GIF format")
	registerFormat("targa", &opts.FmtTarga, output.FormatTarga, "Output Targa format")
	registerFormat("rle", &opts.FmtRLE, output.FormatRLE, "Output RLE format")

	_ = flags.MarkHidden("cpuprofile")
	return cmd
}

// Execute runs the djpeg CLI.
func Execute() error {
	return NewRootCommand().Execute()
}

func startCPUProfile(path string) (func(), error) {
	if path == "" {
		return func() {}, nil
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("creating CPU profile %s: %w", path, err)
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("starting CPU profile %s: %w", path, err)
	}
	return func() {
		pprof.StopCPUProfile()
		_ = f.Close()
	}, nil
}

// Decompress reads a JPEG from input and writes the decoded image to out
// in the requested format.
func Decompress(input io.Reader, out io.Writer, opts *Options) error {
	if opts == nil {
		opts = &Options{Format: output.FormatPPM}
	}
	format := opts.Format
	if format == "" {
		format = output.FormatPPM
	}
	if err := validateUnsupportedOptions(opts); err != nil {
		return err
	}
	decodeOptions, maxMemBytes, err := decoderOptions(opts)
	if err != nil {
		return err
	}

	// Read color map if specified
	var colormap *output.Colormap
	if opts.MapFile != "" {
		f, err := os.Open(opts.MapFile)
		if err != nil {
			return fmt.Errorf("can't open color map file %s: %w", opts.MapFile, err)
		}
		defer f.Close()
		colormap, err = output.ReadColorMap(f)
		if err != nil {
			return fmt.Errorf("reading color map: %w", err)
		}
	}

	// Create the output format writer
	w, err := output.NewWriter(format)
	if err != nil {
		return fmt.Errorf("creating output writer: %w", err)
	}

	// Create decoder and read the JPEG header
	dec := djpeg.NewDecoder(input, decodeOptions...)

	header, err := dec.ReadHeader()
	if err != nil {
		return fmt.Errorf("reading JPEG header: %w", err)
	}

	// Start decompression (sets up pipeline)
	if err := dec.Start(); err != nil {
		return fmt.Errorf("starting decompression: %w", err)
	}

	outputConfig := dec.OutputConfig()
	outputWidth := outputConfig.Width
	outputHeight := outputConfig.Height
	outputComponents := outputConfig.Components

	// Build output image info
	var colorSpace output.ColorSpace
	switch outputConfig.PixelFormat {
	case djpeg.PixelFormatGray8:
		colorSpace = output.ColorSpaceGrayscale
	case djpeg.PixelFormatRGB24:
		colorSpace = output.ColorSpaceRGB
	case djpeg.PixelFormatYCbCr24:
		colorSpace = output.ColorSpaceYCbCr
	case djpeg.PixelFormatBigGamutYCbCr24:
		colorSpace = output.ColorSpaceBigGamutYCbCr
	case djpeg.PixelFormatCMYK32:
		colorSpace = output.ColorSpaceCMYK
	case djpeg.PixelFormatYCCK32:
		colorSpace = output.ColorSpaceYCCK
	default:
		return fmt.Errorf("%w: cmd/djpeg output writers do not support %s pixels", djpeg.ErrUnsupported, outputConfig.PixelFormat)
	}

	info := &output.ImageInfo{
		Width:         outputWidth,
		Height:        outputHeight,
		NumComponents: outputComponents,
		ColorSpace:    colorSpace,
		InvertedCMYK:  header.SawAdobeMarker,
		XDensity:      int(header.XDensity),
		YDensity:      int(header.YDensity),
		DensityUnit:   int(header.DensityUnit),
		DataPrecision: 8,
	}

	quantizeOptions, err := prepareQuantization(opts, format, info, colormap)
	if err != nil {
		return err
	}

	if opts.Verbose {
		stderr := opts.Stderr
		if stderr == nil {
			stderr = os.Stderr
		}
		inW, inH := header.ImageWidth, header.ImageHeight
		if inW == 0 {
			inW = header.Width
		}
		if inH == 0 {
			inH = header.Height
		}
		fmt.Fprintf(stderr, "Input: %dx%d, %d components\n",
			inW, inH, header.InputComponents)
		fmt.Fprintf(stderr, "Output: %dx%d, %d components\n",
			outputWidth, outputHeight, outputComponents)
		fmt.Fprintf(stderr, "Output format: %s\n", format)
		if opts.Grayscale {
			fmt.Fprintf(stderr, "Color space: grayscale\n")
		}
		if opts.NumColors > 0 {
			fmt.Fprintf(stderr, "Colors: %d\n", opts.NumColors)
		}
	}

	if outputWidth <= 0 || outputHeight <= 0 || outputComponents <= 0 {
		return fmt.Errorf("%w: invalid decoded dimensions %dx%dx%d", djpeg.ErrInvalidJPEG, outputWidth, outputHeight, outputComponents)
	}
	if int64(outputWidth) > math.MaxInt64/int64(outputComponents) {
		return fmt.Errorf("%w: output row stride overflow", djpeg.ErrMemoryLimit)
	}
	rowStride := outputWidth * outputComponents

	if info.QuantizeColors {
		if maxMemBytes > 0 {
			if int64(outputHeight) > math.MaxInt64/int64(rowStride) || int64(outputHeight)*int64(rowStride) > maxMemBytes {
				return fmt.Errorf("%w: quantized output buffer exceeds maxmemory %d", djpeg.ErrMemoryLimit, maxMemBytes)
			}
		}
		rows, err := readDecodedRows(dec, outputHeight, rowStride)
		if err != nil {
			return err
		}
		if err := dec.Finish(); err != nil {
			return fmt.Errorf("finishing decompression: %w", err)
		}
		indexRows, qmap, err := output.QuantizeRows(rows, info, quantizeOptions)
		if err != nil {
			return fmt.Errorf("%w: quantizing output: %v", djpeg.ErrInvalidOption, err)
		}
		info.Colormap = qmap
		info.DesiredColors = qmap.NumColors

		if err := w.Start(out, info); err != nil {
			return fmt.Errorf("starting output: %w", err)
		}
		for y, row := range indexRows {
			if err := w.WriteScanline(row); err != nil {
				return fmt.Errorf("writing scanline %d: %w", y, err)
			}
		}
		if err := w.Finish(); err != nil {
			return fmt.Errorf("finishing output: %w", err)
		}
		return nil
	}

	// For buffered output writers (BMP, OS/2, GIF, RLE), enforce maxmemory before allocating full frame.
	if maxMemBytes > 0 && formatBuffersFullFrame(format) {
		bytesPerPx := int64(3)
		if colorSpace == output.ColorSpaceGrayscale {
			bytesPerPx = 1
		}
		est := int64(outputHeight) * int64(outputWidth) * bytesPerPx
		if est > maxMemBytes {
			return fmt.Errorf("%w: %s output buffer needs %d bytes, limit is %d", djpeg.ErrMemoryLimit, format, est, maxMemBytes)
		}
	}

	// Start the output writer
	if err := w.Start(out, info); err != nil {
		return fmt.Errorf("starting output: %w", err)
	}

	// Read and write scanlines
	scanline := make([]byte, rowStride)
	scanlineRows := [][]byte{scanline}
	for y := 0; y < outputHeight; y++ {
		n, err := dec.ReadScanlines(scanlineRows)
		if err != nil {
			return fmt.Errorf("reading scanline %d: %w", y, err)
		}
		if n == 0 {
			break
		}
		if err := w.WriteScanline(scanline); err != nil {
			return fmt.Errorf("writing scanline %d: %w", y, err)
		}
	}

	// Finish
	if err := dec.Finish(); err != nil {
		return fmt.Errorf("finishing decompression: %w", err)
	}
	if err := w.Finish(); err != nil {
		return fmt.Errorf("finishing output: %w", err)
	}

	return nil
}

func formatBuffersFullFrame(format output.Format) bool {
	switch format {
	case output.FormatBMP, output.FormatBMPOS2, output.FormatGIF, output.FormatGIF0, output.FormatRLE:
		return true
	default:
		return false
	}
}

func prepareQuantization(opts *Options, format output.Format, info *output.ImageInfo, colormap *output.Colormap) (output.QuantizeOptions, error) {
	dither, err := output.ParseDitherMode(opts.DitherMode)
	if err != nil {
		return output.QuantizeOptions{}, fmt.Errorf("%w: %v", djpeg.ErrInvalidOption, err)
	}

	desiredColors := opts.NumColors
	quantize := desiredColors > 0 || colormap != nil
	if (format == output.FormatGIF || format == output.FormatGIF0) && colorSpaceNeedsGIFPalette(info.ColorSpace) {
		quantize = true
		if desiredColors == 0 && colormap == nil {
			desiredColors = 256
			if opts.Fast {
				desiredColors = 216
			}
		}
	}
	if opts.Fast && quantize && desiredColors == 0 && colormap == nil {
		desiredColors = 216
	}
	if dither == output.DitherDefault && opts.Fast && quantize {
		dither = output.DitherOrdered
	}

	if quantize {
		info.QuantizeColors = true
		info.DesiredColors = desiredColors
		info.Colormap = colormap
		if colormap != nil {
			info.DesiredColors = colormap.NumColors
		}
	}

	return output.QuantizeOptions{
		DesiredColors: desiredColors,
		Colormap:      colormap,
		Dither:        dither,
		OnePass:       opts.OnePass || opts.Fast,
	}, nil
}

func colorSpaceNeedsGIFPalette(colorSpace output.ColorSpace) bool {
	switch colorSpace {
	case output.ColorSpaceRGB, output.ColorSpaceYCbCr, output.ColorSpaceBigGamutYCbCr, output.ColorSpaceCMYK, output.ColorSpaceYCCK:
		return true
	default:
		return false
	}
}

func readDecodedRows(dec *djpeg.Decoder, outputHeight, rowStride int) ([][]byte, error) {
	rows := make([][]byte, 0, outputHeight)
	scanline := make([]byte, rowStride)
	for y := 0; y < outputHeight; y++ {
		n, err := dec.ReadScanlines([][]byte{scanline})
		if err != nil {
			return nil, fmt.Errorf("reading scanline %d: %w", y, err)
		}
		if n == 0 {
			break
		}
		row := make([]byte, rowStride)
		copy(row, scanline)
		rows = append(rows, row)
	}
	if len(rows) != outputHeight {
		return nil, fmt.Errorf("decoded %d scanlines, want %d", len(rows), outputHeight)
	}
	return rows, nil
}

func validateUnsupportedOptions(opts *Options) error {
	if opts == nil {
		return nil
	}
	if opts.OutputColorSpace != "" {
		outputColorSpace, err := djpeg.ParseOutputColorSpace(opts.OutputColorSpace)
		if err != nil {
			return err
		}
		if opts.Grayscale && outputColorSpace != djpeg.ColorSpaceUnknown && outputColorSpace != djpeg.ColorSpaceGray {
			return fmt.Errorf("%w: --output-colorspace conflicts with --grayscale", djpeg.ErrInvalidOption)
		}
		if opts.ForceRGB && outputColorSpace != djpeg.ColorSpaceUnknown && outputColorSpace != djpeg.ColorSpaceRGB {
			return fmt.Errorf("%w: --output-colorspace conflicts with --rgb", djpeg.ErrInvalidOption)
		}
	}
	switch {
	case opts.Grayscale && opts.ForceRGB:
		return fmt.Errorf("%w: --grayscale and --rgb cannot be used together", djpeg.ErrInvalidOption)
	case opts.NumColors < 0:
		return fmt.Errorf("%w: --colors must be non-negative", djpeg.ErrInvalidOption)
	default:
		return nil
	}
}

func decoderOptions(opts *Options) ([]djpeg.Option, int64, error) {
	if opts == nil {
		return nil, 0, nil
	}
	decodeOptions := make([]djpeg.Option, 0, 4)
	var maxMemBytes int64
	if opts.Fast {
		decodeOptions = append(decodeOptions, djpeg.WithFast())
	}
	if opts.Compatibility != "" {
		mode, err := djpeg.ParseCompatibilityMode(opts.Compatibility)
		if err != nil {
			return nil, 0, err
		}
		decodeOptions = append(decodeOptions, djpeg.WithCompatibility(mode))
	}
	if opts.Grayscale {
		decodeOptions = append(decodeOptions, djpeg.WithGrayscaleOutput())
	}
	if opts.ForceRGB {
		decodeOptions = append(decodeOptions, djpeg.WithRGBOutput())
	}
	if opts.MaxMemory != "" {
		limit, err := djpeg.ParseMemoryLimit(opts.MaxMemory)
		if err != nil {
			return nil, 0, err
		}
		maxMemBytes = limit
		decodeOptions = append(decodeOptions, djpeg.WithMaxMemory(limit))
	}
	if opts.Scale != "" {
		numerator, denominator, err := djpeg.ParseScale(opts.Scale)
		if err != nil {
			return nil, 0, err
		}
		decodeOptions = append(decodeOptions, djpeg.WithScale(numerator, denominator))
	}
	if opts.DctMethod != "" {
		method, err := djpeg.ParseIDCTMethod(opts.DctMethod)
		if err != nil {
			return nil, 0, err
		}
		decodeOptions = append(decodeOptions, djpeg.WithIDCT(method))
	}
	if opts.NoSmooth {
		decodeOptions = append(decodeOptions, djpeg.WithNoSmooth())
	}
	if opts.TurboFancy {
		decodeOptions = append(decodeOptions, djpeg.WithTurboFancy())
	}
	if opts.InputColorSpace != "" {
		space, err := djpeg.ParseInputColorSpace(opts.InputColorSpace)
		if err != nil {
			return nil, 0, err
		}
		decodeOptions = append(decodeOptions, djpeg.WithInputColorSpace(space))
	}
	if opts.OutputColorSpace != "" {
		space, err := djpeg.ParseOutputColorSpace(opts.OutputColorSpace)
		if err != nil {
			return nil, 0, err
		}
		if space != djpeg.ColorSpaceUnknown {
			decodeOptions = append(decodeOptions, djpeg.WithOutputColorSpace(space))
		}
	}
	if opts.ColorTransform != "" {
		transform, err := djpeg.ParseColorTransform(opts.ColorTransform)
		if err != nil {
			return nil, 0, err
		}
		decodeOptions = append(decodeOptions, djpeg.WithColorTransform(transform))
	}
	return decodeOptions, maxMemBytes, nil
}
