//go:build !unix

package djpegcli

import (
	"fmt"
	"os"

	djpeg "github.com/dh-kam/djpeg-go"
)

func openCPUProfileFile(path string) (*os.File, error) {
	if lstat, err := os.Lstat(path); err == nil && lstat.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: cpuprofile %s must not be a symlink", djpeg.ErrInvalidOption, path)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("creating CPU profile %s: %w", path, err)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("stating CPU profile %s: %w", path, err)
	}
	if !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%w: cpuprofile %s must be a regular file", djpeg.ErrInvalidOption, path)
	}
	return f, nil
}
