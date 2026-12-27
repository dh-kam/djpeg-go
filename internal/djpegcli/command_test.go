package djpegcli

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/internal/output"
)

func loadCLIFixture(t *testing.T, rel string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "tests", "testdata", rel))
	if err != nil {
		t.Fatalf("read fixture %s: %v", rel, err)
	}
	return data
}

func TestNewRootCommandGrayscaleAndRGBFlagsWorkEndToEnd(t *testing.T) {
	colorData := loadCLIFixture(t, "test_420.jpg")
	grayData := loadCLIFixture(t, "gray_8x8.jpg")

	// --grayscale must produce P5 PGM (not silently overridden by --output-colorspace=auto).
	cmd := NewRootCommand()
	var out bytes.Buffer
	cmd.SetIn(bytes.NewReader(colorData))
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--grayscale"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("--grayscale failed: %v", err)
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("P5\n")) {
		t.Fatalf("--grayscale output header = %q, want P5", out.Bytes()[:min(16, out.Len())])
	}

	// --rgb on grayscale JPEG must produce P6 PPM.
	cmd = NewRootCommand()
	out.Reset()
	cmd.SetIn(bytes.NewReader(grayData))
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--rgb"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("--rgb failed: %v", err)
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("P6\n")) {
		t.Fatalf("--rgb output header = %q, want P6", out.Bytes()[:min(16, out.Len())])
	}
}

func TestNewRootCommandLastFormatFlagWins(t *testing.T) {
	data := loadCLIFixture(t, "gray_8x8.jpg")

	// --pnm --bmp -> BMP wins
	cmd := NewRootCommand()
	var out bytes.Buffer
	cmd.SetIn(bytes.NewReader(data))
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--pnm", "--bmp"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("--pnm --bmp failed: %v", err)
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("BM")) {
		t.Fatalf("--pnm --bmp did not select BMP, got prefix %q", out.Bytes()[:min(4, out.Len())])
	}

	// --bmp --pnm -> PNM wins
	cmd = NewRootCommand()
	out.Reset()
	cmd.SetIn(bytes.NewReader(data))
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--bmp", "--pnm"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("--bmp --pnm failed: %v", err)
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("P5\n")) {
		t.Fatalf("--bmp --pnm did not select PNM, got prefix %q", out.Bytes()[:min(4, out.Len())])
	}
}

func TestNewRootCommandQuantizedBMPIsValid8Bit(t *testing.T) {
	data := loadCLIFixture(t, "test_color.jpg")
	cmd := NewRootCommand()
	var out bytes.Buffer
	cmd.SetIn(bytes.NewReader(data))
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--colors", "16", "--bmp"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("--colors 16 --bmp failed: %v", err)
	}
	b := out.Bytes()
	if len(b) < 54 || b[0] != 'B' || b[1] != 'M' {
		t.Fatalf("invalid BMP output len=%d", len(b))
	}
	bfSize := binary.LittleEndian.Uint32(b[2:6])
	bpp := binary.LittleEndian.Uint16(b[28:30])
	if int(bfSize) != len(b) {
		t.Fatalf("BMP bfSize=%d != actual len=%d", bfSize, len(b))
	}
	if bpp != 8 {
		t.Fatalf("quantized BMP bpp=%d, want 8", bpp)
	}
}

func TestNewRootCommandRefusesInPlaceOverwriteAndDeferredOutfileCreation(t *testing.T) {
	dir := t.TempDir()
	data := loadCLIFixture(t, "gray_8x8.jpg")
	inPath := filepath.Join(dir, "img.jpg")
	if err := os.WriteFile(inPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. --outfile img.jpg img.jpg must fail AND preserve img.jpg intact.
	cmd := NewRootCommand()
	cmd.SetArgs([]string{"--outfile", inPath, inPath})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error when outfile is the same as input file")
	}
	after, err := os.ReadFile(inPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, data) {
		t.Fatalf("input file was modified/truncated: len=%d, want %d", len(after), len(data))
	}

	// 2. Invalid JPEG input must not create/leave an empty output file.
	outPath := filepath.Join(dir, "should_not_exist.ppm")
	cmd = NewRootCommand()
	cmd.SetIn(bytes.NewReader([]byte("not a jpeg")))
	cmd.SetArgs([]string{"--outfile", outPath})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error for invalid JPEG")
	}
	if _, err := os.Stat(outPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("output file should not exist on failed decode, stat err = %v", err)
	}
}

type failingOutWriter struct{ err error }

func (f failingOutWriter) Write([]byte) (int, error) { return 0, f.err }

func TestNewRootCommandPropagatesFlushWriteError(t *testing.T) {
	data := loadCLIFixture(t, "gray_8x8.jpg")
	sentinel := errors.New("stdout broken")
	cmd := NewRootCommand()
	cmd.SetIn(bytes.NewReader(data))
	cmd.SetOut(failingOutWriter{err: sentinel})
	cmd.SetArgs([]string{"--ppm"})
	if err := cmd.Execute(); !errors.Is(err, sentinel) {
		t.Fatalf("Execute err = %v, want %v", err, sentinel)
	}
}

func TestNewRootCommandConcurrentExecutionRaceFree(t *testing.T) {
	data := loadCLIFixture(t, "gray_8x8.jpg")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cmd := NewRootCommand()
			var out bytes.Buffer
			cmd.SetIn(bytes.NewReader(data))
			cmd.SetOut(&out)
			if i%2 == 0 {
				cmd.SetArgs([]string{"--rgb", "--ppm"})
			} else {
				cmd.SetArgs([]string{"--grayscale", "--bmp"})
			}
			if err := cmd.Execute(); err != nil {
				t.Errorf("goroutine %d Execute failed: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
}

func TestDecompressNilOptionsDoesNotPanic(t *testing.T) {
	data := loadCLIFixture(t, "gray_8x8.jpg")
	var out bytes.Buffer
	if err := Decompress(bytes.NewReader(data), &out, nil); err != nil {
		t.Fatalf("Decompress(nil opts): %v", err)
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("P5\n")) {
		t.Fatalf("unexpected output prefix %q", out.Bytes()[:min(8, out.Len())])
	}
}

func TestCLIStreamingFailurePreservesExistingOutfile(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "existing.ppm")
	sentinel := []byte("ORIGINAL-PRECIOUS-DATA")
	if err := os.WriteFile(outPath, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}

	// Use a real color image (>4 KiB PPM output so bufio flushes mid-decode) with a
	// corrupt trailing marker replacing EOI so Finish fails after streaming bytes.
	data := append([]byte(nil), loadCLIFixture(t, "test_color.jpg")...)
	if len(data) < 4 || data[len(data)-2] != 0xFF || data[len(data)-1] != 0xD9 {
		t.Fatal("fixture does not end with EOI")
	}
	// Replace trailing EOI with an invalid reserved marker 0xFF 0x02 so Finish fails.
	data[len(data)-1] = 0x02
	data = append(data, 0x00, 0x02)

	cmd := NewRootCommand()
	cmd.SetIn(bytes.NewReader(data))
	cmd.SetArgs([]string{"--outfile", outPath, "--ppm"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected streaming decode error on corrupt trailing marker")
	}

	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("existing outfile disappeared: %v", err)
	}
	if !bytes.Equal(got, sentinel) {
		t.Fatalf("existing outfile was truncated/corrupted: got %q, want %q", got, sentinel)
	}
}

func TestCLIRefusesStdinSameFileAndCPUProfileConflicts(t *testing.T) {
	dir := t.TempDir()
	data := loadCLIFixture(t, "gray_8x8.jpg")
	inPath := filepath.Join(dir, "photo.jpg")
	if err := os.WriteFile(inPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Stdin redirected from the same file as --outfile must be rejected.
	f, err := os.Open(inPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd := NewRootCommand()
	cmd.SetIn(f)
	cmd.SetArgs([]string{"--outfile", inPath})
	err = cmd.Execute()
	_ = f.Close()
	if !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("stdin SameFile err = %v, want ErrInvalidOption", err)
	}

	// 2. --cpuprofile pointing to input file must be rejected without clobbering it.
	cmd = NewRootCommand()
	cmd.SetArgs([]string{"--cpuprofile", inPath, inPath})
	if err := cmd.Execute(); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("cpuprofile SameFile err = %v, want ErrInvalidOption", err)
	}
	after, _ := os.ReadFile(inPath)
	if !bytes.Equal(after, data) {
		t.Fatal("input file was modified by --cpuprofile conflict")
	}

	// 3. Invalid CLI flags must fail BEFORE creating --cpuprofile.
	profPath := filepath.Join(dir, "should_not_create.prof")
	cmd = NewRootCommand()
	cmd.SetIn(bytes.NewReader(data))
	cmd.SetArgs([]string{"--colors", "1", "--cpuprofile", profPath})
	if err := cmd.Execute(); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("--colors 1 err = %v, want ErrInvalidOption", err)
	}
	if _, err := os.Stat(profPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cpuprofile created despite invalid CLI options: stat err = %v", err)
	}
}

func TestCLIFlagEdgeCasesAndMaxMemoryAccounting(t *testing.T) {
	data := loadCLIFixture(t, "gray_8x8.jpg")

	// --bmp --bmp=false reverts to default PPM.
	cmd := NewRootCommand()
	var out bytes.Buffer
	cmd.SetIn(bytes.NewReader(data))
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--bmp", "--bmp=false"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("--bmp --bmp=false: %v", err)
	}
	if !bytes.HasPrefix(out.Bytes(), []byte("P5\n")) {
		t.Fatalf("--bmp --bmp=false output prefix = %q, want P5", out.Bytes()[:min(8, out.Len())])
	}

	// --compatibility ijg9 --turbo-fancy must fail as conflicting options.
	cmd = NewRootCommand()
	cmd.SetIn(bytes.NewReader(data))
	cmd.SetArgs([]string{"--compatibility", "ijg9", "--turbo-fancy"})
	if err := cmd.Execute(); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("conflicting compatibility + turbo-fancy err = %v, want ErrInvalidOption", err)
	}

	// Tall narrow BMP estimate accounts for per-row slice header + 4-byte padding.
	est, ok := estimateBufferedWriterMemory(1, 65500, output.ColorSpaceGrayscale, output.FormatBMP, false)
	if !ok || est < 2_000_000 {
		t.Fatalf("1x65500 BMP memory estimate = %d (ok=%v), want >= 2_000_000", est, ok)
	}
	// Wide Floyd-Steinberg estimate accounts for 2*(width+2)*ch*8 error buffers.
	qest, ok := estimateQuantizedCLIMemory(65500, 1, 3, output.FormatPPM, output.QuantizeOptions{Dither: output.DitherFS})
	if !ok || qest < 3_000_000 {
		t.Fatalf("65500x1 FS quantized memory estimate = %d (ok=%v), want >= 3_000_000", qest, ok)
	}
}

func TestHardeningAdversarialCLIUmaskMapConflictAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	data := loadCLIFixture(t, "gray_8x8.jpg")
	inPath := filepath.Join(dir, "in.jpg")
	if err := os.WriteFile(inPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	mapPath := filepath.Join(dir, "palette.ppm")
	mapData := []byte("P6\n2 1\n255\n\x00\x00\x00\xff\xff\xff")
	if err := os.WriteFile(mapPath, mapData, 0o600); err != nil {
		t.Fatal(err)
	}

	// [H7] --cpuprofile or --outfile pointing to --map must fail WITHOUT clobbering --map.
	cmd := NewRootCommand()
	cmd.SetArgs([]string{"--map", mapPath, "--cpuprofile", mapPath, inPath})
	if err := cmd.Execute(); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("--map == --cpuprofile err = %v, want ErrInvalidOption", err)
	}
	after, _ := os.ReadFile(mapPath)
	if !bytes.Equal(after, mapData) {
		t.Fatal("map file was truncated/modified when --cpuprofile conflicted with --map")
	}

	cmd = NewRootCommand()
	cmd.SetArgs([]string{"--map", mapPath, "--outfile", mapPath, inPath})
	if err := cmd.Execute(); !errors.Is(err, djpeg.ErrInvalidOption) {
		t.Fatalf("--map == --outfile err = %v, want ErrInvalidOption", err)
	}
	after, _ = os.ReadFile(mapPath)
	if !bytes.Equal(after, mapData) {
		t.Fatal("map file was modified when --outfile conflicted with --map")
	}

	// [M6] sameTargetPath detects identical non-existent target via symlinked parent dir,
	// and --cpuprofile rejects a symlink target.
	if runtime.GOOS != "windows" {
		realDir := filepath.Join(dir, "real")
		if err := os.Mkdir(realDir, 0o700); err != nil {
			t.Fatal(err)
		}
		linkDir := filepath.Join(dir, "link")
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Fatal(err)
		}
		outViaReal := filepath.Join(realDir, "same.out")
		profViaLink := filepath.Join(linkDir, "same.out")
		if !sameTargetPath(outViaReal, profViaLink) {
			t.Fatal("sameTargetPath failed to detect symlinked parent directory collision")
		}
		cmd = NewRootCommand()
		cmd.SetArgs([]string{"--outfile", outViaReal, "--cpuprofile", profViaLink, inPath})
		if err := cmd.Execute(); !errors.Is(err, djpeg.ErrInvalidOption) {
			t.Fatalf("symlinked parent conflict err = %v, want ErrInvalidOption", err)
		}
	}
}
