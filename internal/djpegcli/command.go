// Package djpegcli implements the djpeg command-line interface.
package djpegcli

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/internal/output"
	"github.com/spf13/cobra"
)

const maxPooledCLIScanlineBytes = 256 * 1024

var cliScanlinePool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 32*1024)
		return &b
	},
}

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
	OnePassSet       bool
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
	} else if *f.target == f.format {
		*f.target = output.FormatPPM
	}
	return nil
}

func (f *formatFlagValue) Type() string { return "bool" }

// lazyOutFile defers file creation until the first output byte is written and,
// for regular/new files, stages output into a same-directory temp file that is
// atomically renamed into place only on Commit. On Abort (any decode or flush
// error), the temp file is removed and any pre-existing OutFile stays intact.
type lazyOutFile struct {
	path         string
	inputFile    *os.File
	mapFile      string
	file         *os.File
	tmpPath      string
	existingPerm os.FileMode
	hasExisting  bool
}

func (l *lazyOutFile) Write(p []byte) (int, error) {
	if l.file == nil {
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	return l.file.Write(p)
}

// createTempFile creates a unique temporary file in dir with the given mode.
// For brand-new outputs perm is 0666 so the kernel applies the process umask
// atomically; when replacing an existing file perm is 0600 so private files
// are never staged world-readable before Commit applies f.Chmod.
func createTempFile(dir string, perm os.FileMode) (*os.File, error) {
	var rnd [8]byte
	for attempt := 0; attempt < 64; attempt++ {
		if _, err := rand.Read(rnd[:]); err != nil {
			return nil, err
		}
		name := filepath.Join(dir, ".djpeg-tmp-"+hex.EncodeToString(rnd[:]))
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("could not allocate temporary file in %s", dir)
}

func (l *lazyOutFile) openSpecialDirect() error {
	f, err := os.OpenFile(l.path, os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("can't open %s: %w", l.path, err)
	}
	fst, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("can't stat %s: %w", l.path, err)
	}
	if fst.Mode().IsRegular() {
		_ = f.Close()
		return fmt.Errorf("%w: output path %s changed to a regular file during open", djpeg.ErrInvalidOption, l.path)
	}
	if l.inputFile != nil {
		if inInfo, err := l.inputFile.Stat(); err == nil && os.SameFile(inInfo, fst) {
			_ = f.Close()
			return fmt.Errorf("%w: output file %s matches input file", djpeg.ErrInvalidOption, l.path)
		}
	}
	l.file = f
	return nil
}

func (l *lazyOutFile) open() error {
	if lstat, err := os.Lstat(l.path); err == nil {
		if lstat.Mode()&os.ModeSymlink != 0 {
			// Follow symlink only for special devices like /dev/null; for regular
			// targets or broken links, stage a fresh file without copying target mode.
			if st, serr := os.Stat(l.path); serr == nil && !st.Mode().IsRegular() {
				return l.openSpecialDirect()
			}
		} else if !lstat.Mode().IsRegular() {
			// Special file such as /dev/null, FIFO, or character device: open directly.
			return l.openSpecialDirect()
		} else {
			l.existingPerm = lstat.Mode().Perm()
			l.hasExisting = true
		}
	}
	dir := filepath.Dir(l.path)
	initialPerm := os.FileMode(0o666)
	if l.hasExisting {
		initialPerm = 0o600
	}
	tmp, err := createTempFile(dir, initialPerm)
	if err != nil {
		return fmt.Errorf("can't open %s: %w", l.path, err)
	}
	l.file = tmp
	l.tmpPath = tmp.Name()
	return nil
}

func (l *lazyOutFile) Commit() error {
	if l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	if l.tmpPath != "" && l.hasExisting {
		if err := f.Chmod(l.existingPerm); err != nil {
			_ = f.Close()
			_ = os.Remove(l.tmpPath)
			l.tmpPath = ""
			return err
		}
	}
	if err := f.Close(); err != nil {
		if l.tmpPath != "" {
			_ = os.Remove(l.tmpPath)
			l.tmpPath = ""
		}
		return err
	}
	if l.tmpPath != "" {
		tmp := l.tmpPath
		l.tmpPath = ""
		// Re-check against input/map files right before rename to close TOCTOU windows.
		if fileMatchesPath(l.inputFile, l.path) {
			_ = os.Remove(tmp)
			return fmt.Errorf("%w: output file %s matches input file", djpeg.ErrInvalidOption, l.path)
		}
		if l.mapFile != "" && sameTargetPath(l.mapFile, l.path) {
			_ = os.Remove(tmp)
			return fmt.Errorf("%w: output file %s must not be the same as map file %s", djpeg.ErrInvalidOption, l.path, l.mapFile)
		}
		if err := os.Rename(tmp, l.path); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	return nil
}

func (l *lazyOutFile) Abort() {
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	if l.tmpPath != "" {
		_ = os.Remove(l.tmpPath)
		l.tmpPath = ""
	}
}

// canonicalPathForCompare resolves symlinks up to the deepest existing
// ancestor so two non-existent paths through symlinked directories compare equal.
func canonicalPathForCompare(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	var tail []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved
		}
	}
}

func sameTargetPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if aInfo, err := os.Stat(a); err == nil {
		if bInfo, err := os.Stat(b); err == nil {
			return os.SameFile(aInfo, bInfo)
		}
	}
	ca, cb := canonicalPathForCompare(a), canonicalPathForCompare(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func fileMatchesPath(f *os.File, target string) bool {
	if f == nil || target == "" {
		return false
	}
	inInfo, err := f.Stat()
	if err != nil {
		return false
	}
	outInfo, err := os.Stat(target)
	if err != nil {
		return false
	}
	return os.SameFile(inInfo, outInfo)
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
			opts.OnePassSet = cmd.Flags().Changed("onepass")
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
			opts.Stderr = cmd.ErrOrStderr()

			// Validate CLI options before opening output/profile files.
			if err := validateUnsupportedOptions(opts); err != nil {
				return err
			}
			if _, _, err := decoderOptions(opts); err != nil {
				return err
			}

			// Open input file or stdin
			var input io.Reader
			var inputFile *os.File
			var statFile *os.File
			if opts.InputFile != "" {
				f, err := os.Open(opts.InputFile)
				if err != nil {
					return fmt.Errorf("can't open %s: %w", opts.InputFile, err)
				}
				input = f
				inputFile = f
				statFile = f
				defer inputFile.Close()
			} else {
				input = cmd.InOrStdin()
				if f, ok := input.(*os.File); ok {
					statFile = f
				}
			}

			// Refuse to overwrite the input file (including redirected stdin) or --map file in place.
			if fileMatchesPath(statFile, opts.OutFile) {
				inName := opts.InputFile
				if inName == "" {
					inName = "stdin"
				}
				return fmt.Errorf("%w: output file %s must not be the same as input file %s", djpeg.ErrInvalidOption, opts.OutFile, inName)
			}
			if opts.MapFile != "" && sameTargetPath(opts.MapFile, opts.OutFile) {
				return fmt.Errorf("%w: output file %s must not be the same as map file %s", djpeg.ErrInvalidOption, opts.OutFile, opts.MapFile)
			}
			if opts.CPUProfile != "" {
				if fileMatchesPath(statFile, opts.CPUProfile) {
					return fmt.Errorf("%w: cpuprofile %s must not be the same as input file", djpeg.ErrInvalidOption, opts.CPUProfile)
				}
				if sameTargetPath(opts.OutFile, opts.CPUProfile) {
					return fmt.Errorf("%w: cpuprofile %s must not be the same as output file %s", djpeg.ErrInvalidOption, opts.CPUProfile, opts.OutFile)
				}
				if opts.MapFile != "" && sameTargetPath(opts.MapFile, opts.CPUProfile) {
					return fmt.Errorf("%w: cpuprofile %s must not be the same as map file %s", djpeg.ErrInvalidOption, opts.CPUProfile, opts.MapFile)
				}
			}

			stopProfile, err := startCPUProfile(opts.CPUProfile)
			if err != nil {
				return err
			}
			defer stopProfile()

			// Stage file output atomically so streaming decode errors never
			// truncate or destroy an existing OutFile.
			var outWriter io.Writer
			var lazyOut *lazyOutFile
			if opts.OutFile != "" {
				lazyOut = &lazyOutFile{
					path:      opts.OutFile,
					inputFile: statFile,
					mapFile:   opts.MapFile,
				}
				outWriter = lazyOut
			} else {
				outWriter = cmd.OutOrStdout()
			}

			// Buffer output for performance
			bufOut := bufio.NewWriterSize(outWriter, 64*1024)
			if err := Decompress(input, bufOut, opts); err != nil {
				if lazyOut != nil {
					lazyOut.Abort()
				}
				return err
			}
			if err := bufOut.Flush(); err != nil {
				if lazyOut != nil {
					lazyOut.Abort()
				}
				return fmt.Errorf("flushing output: %w", err)
			}
			if lazyOut != nil {
				if err := lazyOut.Commit(); err != nil {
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
	f, err := openCPUProfileFile(path)
	if err != nil {
		return nil, err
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
		colormap, err = output.ReadColorMapWithLimit(f, maxMemBytes)
		if err != nil {
			if maxMemBytes > 0 && strings.Contains(err.Error(), "memory limit") {
				return fmt.Errorf("%w: %v", djpeg.ErrMemoryLimit, err)
			}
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
	defer dec.Abort()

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
	if err := checkFormatDimensions(format, outputWidth, outputHeight); err != nil {
		return err
	}
	maxInt := int64(int(^uint(0) >> 1))
	if int64(outputWidth) > maxInt/int64(outputComponents) {
		return fmt.Errorf("%w: output row stride overflow", djpeg.ErrMemoryLimit)
	}
	rowStride := outputWidth * outputComponents

	if info.QuantizeColors {
		if maxMemBytes > 0 {
			liveDec := dec.MemoryUsed()
			est, ok := estimateQuantizedCLIMemory(outputWidth, outputHeight, outputComponents, format, quantizeOptions)
			if !ok || liveDec > maxMemBytes || est > maxMemBytes-liveDec {
				return fmt.Errorf("%w: quantized output needs ~%d bytes (decoder live %d), limit is %d", djpeg.ErrMemoryLimit, est, liveDec, maxMemBytes)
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
		rows = nil // release decoded rows before writer allocates buffered frame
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

	// For buffered output writers (BMP, OS/2, GIF, RLE), enforce maxmemory including
	// live decoder buffers before allocating the full output frame.
	if maxMemBytes > 0 && formatBuffersFullFrame(format) {
		liveDec := dec.MemoryUsed()
		est, ok := estimateBufferedWriterMemory(outputWidth, outputHeight, colorSpace, format, false)
		if !ok || liveDec > maxMemBytes || est > maxMemBytes-liveDec {
			return fmt.Errorf("%w: %s output buffer needs ~%d bytes (decoder live %d), limit is %d", djpeg.ErrMemoryLimit, format, est, liveDec, maxMemBytes)
		}
	}

	// Start the output writer
	if err := w.Start(out, info); err != nil {
		return fmt.Errorf("starting output: %w", err)
	}

	// Read and write scanlines
	batchRows := 1
	if maxMemBytes == 0 && outputHeight > 1 {
		batchRows = 16
		if outputHeight < batchRows {
			batchRows = outputHeight
		}
		if int64(batchRows) > maxInt/int64(rowStride) {
			batchRows = 1
		}
	}
	needBuf := batchRows * rowStride
	var scanlineBuf []byte
	if maxMemBytes == 0 && needBuf <= maxPooledCLIScanlineBytes {
		bp := cliScanlinePool.Get().(*[]byte)
		if cap(*bp) < needBuf {
			*bp = make([]byte, needBuf)
		} else {
			*bp = (*bp)[:needBuf]
			clear(*bp)
		}
		scanlineBuf = *bp
		defer func() {
			if cap(*bp) <= maxPooledCLIScanlineBytes {
				*bp = (*bp)[:0]
				cliScanlinePool.Put(bp)
			}
		}()
	} else {
		scanlineBuf = make([]byte, needBuf)
	}
	var scanlineRows [16][]byte
	for i := 0; i < batchRows; i++ {
		scanlineRows[i] = scanlineBuf[i*rowStride : (i+1)*rowStride]
	}
	rowsWritten := 0
	for rowsWritten < outputHeight {
		want := outputHeight - rowsWritten
		if want > batchRows {
			want = batchRows
		}
		n, err := dec.ReadScanlines(scanlineRows[:want])
		if err != nil {
			return fmt.Errorf("reading scanline %d: %w", rowsWritten, err)
		}
		if n == 0 {
			break
		}
		for i := 0; i < n; i++ {
			if err := w.WriteScanline(scanlineRows[i]); err != nil {
				return fmt.Errorf("writing scanline %d: %w", rowsWritten+i, err)
			}
		}
		rowsWritten += n
	}
	if rowsWritten != outputHeight {
		return fmt.Errorf("%w: decoded %d scanlines, want %d", djpeg.ErrInvalidJPEG, rowsWritten, outputHeight)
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

func checkFormatDimensions(format output.Format, width, height int) error {
	switch format {
	case output.FormatBMPOS2, output.FormatGIF, output.FormatGIF0, output.FormatTarga:
		if width > 65535 || height > 65535 {
			return fmt.Errorf("%w: %s dimensions %dx%d exceed 65535", djpeg.ErrUnsupported, format, width, height)
		}
	case output.FormatRLE:
		if width > 32767 || height > 32767 {
			return fmt.Errorf("%w: rle dimensions %dx%d exceed 32767", djpeg.ErrUnsupported, width, height)
		}
	}
	return nil
}

// perRowAllocBytes models the real heap cost of a separately allocated []byte
// row plus its 24-byte slice header in a [][]byte table.
func perRowAllocBytes(rowLen int64) int64 {
	if rowLen < 8 {
		rowLen = 8
	}
	return rowLen + 24
}

func estimateBufferedWriterMemory(width, height int, colorSpace output.ColorSpace, format output.Format, indexed bool) (int64, bool) {
	if width <= 0 || height <= 0 {
		return 0, true
	}
	w64, h64 := int64(width), int64(height)
	bytesPerPx := int64(3)
	if indexed || colorSpace == output.ColorSpaceGrayscale {
		bytesPerPx = 1
	}
	if w64 > math.MaxInt64/bytesPerPx {
		return 0, false
	}
	rowBytes := w64 * bytesPerPx
	if format == output.FormatBMP || format == output.FormatBMPOS2 {
		if rowBytes > math.MaxInt64-3 {
			return 0, false
		}
		rowBytes = (rowBytes + 3) &^ 3
	}
	rowCost := perRowAllocBytes(rowBytes)
	if h64 > math.MaxInt64/rowCost {
		return 0, false
	}
	return h64 * rowCost, true
}

func estimateQuantizedCLIMemory(width, height, components int, format output.Format, qopts output.QuantizeOptions) (int64, bool) {
	if width <= 0 || height <= 0 || components <= 0 {
		return 0, true
	}
	w64, h64, ch := int64(width), int64(height), int64(components)
	if w64 > math.MaxInt64/ch {
		return 0, false
	}
	srcRowCost := perRowAllocBytes(w64 * ch)
	idxRowCost := perRowAllocBytes(w64)
	if h64 > math.MaxInt64/(srcRowCost+idxRowCost) {
		return 0, false
	}
	rowsBytes := h64 * srcRowCost
	indexBytes := h64 * idxRowCost

	var extra int64
	dither := qopts.Dither
	if dither == output.DitherDefault {
		dither = output.DitherFS
	}
	if ch == 3 && dither == output.DitherOrdered && (qopts.Colormap != nil || !qopts.OnePass) {
		dither = output.DitherFS
	}
	if dither == output.DitherFS {
		if w64+2 > math.MaxInt64/(ch*16) {
			return 0, false
		}
		extra += 2 * (w64 + 2) * ch * 8
	}
	if qopts.Colormap == nil && !qopts.OnePass && ch >= 3 {
		// 5-6-5 histogram uses up to 65,536 bins (~128 B/bin across map + *rgbBin + points).
		bins := w64 * h64
		if w64 > math.MaxInt64/h64 || bins > 65536 {
			bins = 65536
		}
		histBytes := bins * 128
		if histBytes > math.MaxInt64-extra {
			return 0, false
		}
		extra += histBytes
	}
	if dither == output.DitherNone && ch == 3 {
		// quantizeNearest allocates a map[uint32]byte cache up to 65,536 entries.
		entries := w64 * h64
		if w64 > math.MaxInt64/h64 || entries > 65536 {
			entries = 65536
		}
		cacheBytes := entries * 48
		if cacheBytes > math.MaxInt64-extra {
			return 0, false
		}
		extra += cacheBytes
	}
	phase1 := rowsBytes + indexBytes
	if extra > math.MaxInt64-phase1 {
		return 0, false
	}
	phase1 += extra

	phase2 := indexBytes
	if formatBuffersFullFrame(format) {
		writerBytes, ok := estimateBufferedWriterMemory(width, height, output.ColorSpaceGrayscale, format, true)
		if !ok || writerBytes > math.MaxInt64-phase2 {
			return 0, false
		}
		phase2 += writerBytes
	}
	if phase2 > phase1 {
		return phase2, true
	}
	return phase1, true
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

	onePass := opts.OnePass
	if !opts.OnePassSet && opts.Fast {
		onePass = true
	}

	return output.QuantizeOptions{
		DesiredColors: desiredColors,
		Colormap:      colormap,
		Dither:        dither,
		OnePass:       onePass,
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
	flat := make([]byte, outputHeight*rowStride)
	rows := make([][]byte, outputHeight)
	for y := 0; y < outputHeight; y++ {
		rows[y] = flat[y*rowStride : (y+1)*rowStride]
	}
	read := 0
	for read < outputHeight {
		step := outputHeight - read
		if step > 16 {
			step = 16
		}
		n, err := dec.ReadScanlines(rows[read : read+step])
		if err != nil {
			return nil, fmt.Errorf("reading scanline %d: %w", read, err)
		}
		if n == 0 {
			break
		}
		read += n
	}
	if read != outputHeight {
		return nil, fmt.Errorf("decoded %d scanlines, want %d", read, outputHeight)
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
	if opts.DitherMode != "" {
		if _, err := output.ParseDitherMode(opts.DitherMode); err != nil {
			return fmt.Errorf("%w: %v", djpeg.ErrInvalidOption, err)
		}
	}
	if opts.TurboFancy {
		compat := strings.ToLower(strings.TrimSpace(opts.Compatibility))
		if compat != "" && compat != "default" {
			return fmt.Errorf("%w: --turbo-fancy cannot be combined with --compatibility %q", djpeg.ErrInvalidOption, opts.Compatibility)
		}
	}
	switch {
	case opts.Grayscale && opts.ForceRGB:
		return fmt.Errorf("%w: --grayscale and --rgb cannot be used together", djpeg.ErrInvalidOption)
	case opts.NumColors < 0 || opts.NumColors == 1 || opts.NumColors > 256:
		return fmt.Errorf("%w: --colors must be 0 or 2..256, got %d", djpeg.ErrInvalidOption, opts.NumColors)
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
