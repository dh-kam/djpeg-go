package djpeg

import (
	"errors"
	"fmt"
	"strings"

	internaldecoder "github.com/dh-kam/djpeg-go/internal/decoder"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

func wrapDecodeError(stage string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, internaldecoder.ErrMemoryLimitExceeded) {
		return fmt.Errorf("%s: %w: %v", stage, ErrMemoryLimit, err)
	}
	if isUnsupportedError(err) {
		return fmt.Errorf("%s: %w: %v", stage, ErrUnsupported, err)
	}
	if isInvalidJPEGError(err) {
		return fmt.Errorf("%s: %w: %v", stage, ErrInvalidJPEG, err)
	}
	return fmt.Errorf("%s: %w", stage, err)
}

func isUnsupportedError(err error) bool {
	if errors.Is(err, internaldecoder.ErrUnsupportedJPEG) ||
		errors.Is(err, marker.ErrSOFUnsupported) ||
		errors.Is(err, marker.ErrBadPrecision) ||
		errors.Is(err, marker.ErrConversionNotImpl) ||
		errors.Is(err, marker.ErrNotImpl) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unsupported") ||
		strings.Contains(msg, "not yet supported")
}

func isInvalidJPEGError(err error) bool {
	return errors.Is(err, marker.ErrNoSOI) ||
		errors.Is(err, marker.ErrNoImage) ||
		errors.Is(err, marker.ErrBadLength) ||
		errors.Is(err, marker.ErrSOFNoSOS) ||
		errors.Is(err, marker.ErrEmptyImage)
}
