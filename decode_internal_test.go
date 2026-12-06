package djpeg

import (
	"errors"
	"fmt"
	"testing"

	internaldecoder "github.com/dh-kam/djpeg-go/internal/decoder"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

func TestIsUnsupportedErrorDoesNotKeyOnArbitraryStrings(t *testing.T) {
	for _, msg := range []string{
		"jpeg: progressive AC scan must contain one block per MCU",
		"jpeg: arithmetic scan failed checksum",
		"caller callback: unsupported EXIF schema",
	} {
		if isUnsupportedError(errors.New(msg)) {
			t.Fatalf("isUnsupportedError(%q) = true, want false", msg)
		}
	}
}

func TestIsUnsupportedErrorMatchesExplicitSentinels(t *testing.T) {
	for _, err := range []error{
		internaldecoder.ErrUnsupportedJPEG,
		fmt.Errorf("wrapped: %w", marker.ErrSOFUnsupported),
		marker.ErrBadPrecision,
		marker.ErrConversionNotImpl,
		marker.ErrNotImpl,
		marker.ErrUnsupported,
	} {
		if !isUnsupportedError(err) {
			t.Fatalf("isUnsupportedError(%v) = false, want true", err)
		}
	}
}
