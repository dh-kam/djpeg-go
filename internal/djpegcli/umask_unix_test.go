//go:build unix

package djpegcli

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	djpeg "github.com/dh-kam/djpeg-go"
)

func TestHardeningCLIOutfileRespectsUmask(t *testing.T) {
	dir := t.TempDir()
	data := loadCLIFixture(t, "gray_8x8.jpg")
	inPath := filepath.Join(dir, "in.jpg")
	if err := os.WriteFile(inPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	oldMask := syscall.Umask(0o077)
	defer syscall.Umask(oldMask)

	secretOut := filepath.Join(dir, "secret.ppm")
	cmd := NewRootCommand()
	cmd.SetArgs([]string{"--outfile", secretOut, inPath})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("decode under umask 0077 failed: %v", err)
	}
	st, err := os.Stat(secretOut)
	if err != nil {
		t.Fatal(err)
	}
	if perm := st.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("new outfile mode = %#o under umask 0077, want no group/other bits", perm)
	}

	// Round-2: Overwriting an existing 0600 file under relaxed umask 0022 must
	// stage the temp file with mode 0600 (never 0644) and preserve 0600 on commit.
	syscall.Umask(0o022)
	privPath := filepath.Join(dir, "private.ppm")
	if err := os.WriteFile(privPath, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	lazy := &lazyOutFile{path: privPath}
	if _, err := lazy.Write([]byte("staged-secret")); err != nil {
		t.Fatalf("lazy.Write: %v", err)
	}
	tmpSt, err := os.Stat(lazy.tmpPath)
	if err != nil {
		lazy.Abort()
		t.Fatalf("stat staged temp: %v", err)
	}
	if perm := tmpSt.Mode().Perm(); perm != 0o600 {
		lazy.Abort()
		t.Fatalf("staged temp mode for existing 0600 file = %#o, want 0600", perm)
	}
	if err := lazy.Commit(); err != nil {
		t.Fatalf("lazy.Commit: %v", err)
	}
	finalSt, err := os.Stat(privPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := finalSt.Mode().Perm(); perm != 0o600 {
		t.Fatalf("committed mode = %#o, want 0600", perm)
	}

	// Round-2: startCPUProfile rejects symlinks (O_NOFOLLOW) and special devices (/dev/null).
	symProf := filepath.Join(dir, "prof-link.pprof")
	if err := os.Symlink(filepath.Join(dir, "real.pprof"), symProf); err != nil {
		t.Fatal(err)
	}
	if stop, err := startCPUProfile(symProf); !errors.Is(err, djpeg.ErrInvalidOption) {
		if stop != nil {
			stop()
		}
		t.Fatalf("startCPUProfile(symlink) err = %v, want ErrInvalidOption", err)
	}
	if stop, err := startCPUProfile(os.DevNull); !errors.Is(err, djpeg.ErrInvalidOption) {
		if stop != nil {
			stop()
		}
		t.Fatalf("startCPUProfile(/dev/null) err = %v, want ErrInvalidOption", err)
	}
}
