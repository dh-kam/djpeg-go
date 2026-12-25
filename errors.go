package djpeg

import (
	"errors"
	"fmt"
	"io"

	internaldecoder "github.com/dh-kam/djpeg-go/internal/decoder"
	"github.com/dh-kam/djpeg-go/internal/marker"
)

func wrapDecodeError(stage string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, marker.ErrBadState) {
		return fmt.Errorf("%s: %w: %w", stage, ErrInvalidOption, err)
	}
	if errors.Is(err, internaldecoder.ErrMemoryLimitExceeded) || errors.Is(err, marker.ErrMarkerLimit) {
		return fmt.Errorf("%s: %w: %w", stage, ErrMemoryLimit, err)
	}
	if isUnsupportedError(err) {
		return fmt.Errorf("%s: %w: %w", stage, ErrUnsupported, err)
	}
	if isInvalidJPEGError(err) {
		return fmt.Errorf("%s: %w: %w", stage, ErrInvalidJPEG, err)
	}
	return fmt.Errorf("%s: %w", stage, err)
}

func isUnsupportedError(err error) bool {
	return errors.Is(err, internaldecoder.ErrUnsupportedJPEG) ||
		errors.Is(err, marker.ErrSOFUnsupported) ||
		errors.Is(err, marker.ErrBadPrecision) ||
		errors.Is(err, marker.ErrConversionNotImpl) ||
		errors.Is(err, marker.ErrNotImpl) ||
		errors.Is(err, marker.ErrUnsupported)
}

func isInvalidJPEGError(err error) bool {
	return errors.Is(err, marker.ErrNoSOI) ||
		errors.Is(err, marker.ErrSOIDuplicate) ||
		errors.Is(err, marker.ErrSOFDuplicate) ||
		errors.Is(err, marker.ErrEmptyImage) ||
		errors.Is(err, marker.ErrBadLength) ||
		errors.Is(err, marker.ErrBadHuffTable) ||
		errors.Is(err, marker.ErrBadDHTIndex) ||
		errors.Is(err, marker.ErrBadDQTIndex) ||
		errors.Is(err, marker.ErrInvalidPrecision) ||
		errors.Is(err, marker.ErrBadSampling) ||
		errors.Is(err, marker.ErrBadComponentID) ||
		errors.Is(err, marker.ErrUnknownMarker) ||
		errors.Is(err, marker.ErrSOFBeforeSOS) ||
		errors.Is(err, marker.ErrSOFBeforeLSE) ||
		errors.Is(err, marker.ErrImageTooBig) ||
		errors.Is(err, marker.ErrBadMCUSize) ||
		errors.Is(err, marker.ErrComponentCount) ||
		errors.Is(err, marker.ErrEOIExpected) ||
		errors.Is(err, marker.ErrNoQuantTable) ||
		errors.Is(err, marker.ErrTooLittleData) ||
		errors.Is(err, marker.ErrNoImage) ||
		errors.Is(err, marker.ErrBadProgression) ||
		errors.Is(err, marker.ErrWidthOverflow) ||
		errors.Is(err, marker.ErrSOFNoSOS) ||
		errors.Is(err, marker.ErrDACIndex) ||
		errors.Is(err, marker.ErrDACValue) ||
		errors.Is(err, marker.ErrTooManyScans) ||
		errors.Is(err, marker.ErrSuspension) ||
		errors.Is(err, internaldecoder.ErrDecodeFailed) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF)
}
