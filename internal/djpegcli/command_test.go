package djpegcli

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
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
