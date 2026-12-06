// Package portable holds the pure-Go pieces shared by the non-djpeg JPEG
// backends: header scanning, output-format planning, raster conversion and PNM
// parsing. It has no os/exec dependency.
package portable

import (
	"fmt"
	"io"

	djpeg "github.com/dh-kam/djpeg-go"
)

// Info is the subset of JPEG header metadata the non-djpeg backends need.
// It is gathered by a small pure-Go marker scan so that Decoder.DecodeConfig
// reports the same metadata (Adobe APP14, component count, ...) for every
// backend without having to run the backend itself.
type Info struct {
	Width, Height int
	Precision     int
	Components    []jpegComponent

	baseline    bool
	progressive bool
	Arithmetic  bool

	sawJFIF          bool
	jfifMajor        uint8
	jfifMinor        uint8
	densityUnit      uint8
	xDensity         uint16
	yDensity         uint16
	SawAdobe         bool
	adobeTransform   uint8
	maxH, maxV       int
	haveFrameHeader  bool
	frameMarkerValue byte
}

type jpegComponent struct {
	id   byte
	h, v int
}

// Scan walks the marker segments up to the first SOS (or EOI) and
// extracts frame, JFIF and Adobe information.
func Scan(data []byte) (*Info, error) {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return nil, fmt.Errorf("%w: missing SOI marker", djpeg.ErrInvalidJPEG)
	}
	info := &Info{}
	pos := 2
	for {
		// Skip to the next marker prefix; tolerate fill bytes.
		for pos < len(data) && data[pos] != 0xFF {
			pos++
		}
		for pos < len(data) && data[pos] == 0xFF {
			pos++
		}
		if pos >= len(data) {
			return nil, fmt.Errorf("%w: unexpected end of data before SOS", djpeg.ErrInvalidJPEG)
		}
		m := data[pos]
		pos++
		switch {
		case m == 0x00 || m == 0x01 || (m >= 0xD0 && m <= 0xD8):
			// Stuffed zero, TEM, RSTn, SOI: no payload.
			continue
		case m == 0xD9: // EOI
			if !info.haveFrameHeader {
				return nil, fmt.Errorf("%w: EOI before frame header", djpeg.ErrInvalidJPEG)
			}
			return nil, fmt.Errorf("%w: SOF without SOS before EOI", djpeg.ErrInvalidJPEG)
		}
		if pos+2 > len(data) {
			return nil, fmt.Errorf("%w: truncated marker 0xFF%02X", djpeg.ErrInvalidJPEG, m)
		}
		length := int(data[pos])<<8 | int(data[pos+1])
		if length < 2 || pos+length > len(data) {
			return nil, fmt.Errorf("%w: invalid length %d for marker 0xFF%02X", djpeg.ErrInvalidJPEG, length, m)
		}
		payload := data[pos+2 : pos+length]
		pos += length

		switch {
		case isSOF(m):
			if info.haveFrameHeader {
				return nil, fmt.Errorf("%w: duplicate SOF marker", djpeg.ErrInvalidJPEG)
			}
			if err := info.parseSOF(m, payload); err != nil {
				return nil, err
			}
		case m == 0xE0:
			info.parseJFIF(payload)
		case m == 0xEE:
			info.parseAdobe(payload)
		case m == 0xDA: // SOS
			if !info.haveFrameHeader {
				return nil, fmt.Errorf("%w: SOS before frame header", djpeg.ErrInvalidJPEG)
			}
			return info, nil
		}
	}
}

func isSOF(m byte) bool {
	return m >= 0xC0 && m <= 0xCF && m != 0xC4 && m != 0xC8 && m != 0xCC
}

func (i *Info) parseSOF(m byte, p []byte) error {
	if len(p) < 6 {
		return fmt.Errorf("%w: short SOF segment", djpeg.ErrInvalidJPEG)
	}
	i.Precision = int(p[0])
	i.Height = int(p[1])<<8 | int(p[2])
	i.Width = int(p[3])<<8 | int(p[4])
	n := int(p[5])
	if n < 1 || len(p) < 6+3*n {
		return fmt.Errorf("%w: bad SOF component count %d", djpeg.ErrInvalidJPEG, n)
	}
	if i.Width == 0 || i.Height == 0 {
		return fmt.Errorf("%w: empty image dimensions %dx%d", djpeg.ErrInvalidJPEG, i.Width, i.Height)
	}
	for c := 0; c < n; c++ {
		off := 6 + 3*c
		comp := jpegComponent{id: p[off], h: int(p[off+1] >> 4), v: int(p[off+1] & 0x0F)}
		if comp.h == 0 || comp.v == 0 {
			return fmt.Errorf("%w: invalid sampling factors for component %d", djpeg.ErrInvalidJPEG, c)
		}
		if comp.h > i.maxH {
			i.maxH = comp.h
		}
		if comp.v > i.maxV {
			i.maxV = comp.v
		}
		i.Components = append(i.Components, comp)
	}
	i.baseline = m == 0xC0
	switch m {
	case 0xC2, 0xC6, 0xCA, 0xCE:
		i.progressive = true
	}
	switch m {
	case 0xC9, 0xCA, 0xCB, 0xCD, 0xCE, 0xCF:
		i.Arithmetic = true
	}
	i.frameMarkerValue = m
	i.haveFrameHeader = true
	return nil
}

func (i *Info) parseJFIF(p []byte) {
	// "JFIF\0" + major, minor, unit, xdens(2), ydens(2)
	if len(p) < 14 || string(p[:5]) != "JFIF\x00" || i.sawJFIF {
		return
	}
	i.sawJFIF = true
	i.jfifMajor = p[5]
	i.jfifMinor = p[6]
	i.densityUnit = p[7]
	i.xDensity = uint16(p[8])<<8 | uint16(p[9])
	i.yDensity = uint16(p[10])<<8 | uint16(p[11])
}

func (i *Info) parseAdobe(p []byte) {
	// "Adobe" + version(2) + flags0(2) + flags1(2) + transform(1)
	if len(p) < 12 || string(p[:5]) != "Adobe" {
		return
	}
	i.SawAdobe = true
	i.adobeTransform = p[11]
}

// inputColorSpace mirrors libjpeg's default_decompress_parms() inference as
// implemented by the pure-Go decoder.
func (i *Info) inputColorSpace() djpeg.ColorSpace {
	c := i.Components
	switch len(c) {
	case 1:
		return djpeg.ColorSpaceGray
	case 3:
		switch {
		case c[0].id == 0x01 && c[1].id == 0x02 && c[2].id == 0x03:
			return djpeg.ColorSpaceYCbCr
		case c[0].id == 0x01 && c[1].id == 0x22 && c[2].id == 0x23:
			return djpeg.ColorSpaceBigGamutYCbCr
		case c[0].id == 'R' && c[1].id == 'G' && c[2].id == 'B':
			return djpeg.ColorSpaceRGB
		case c[0].id == 'r' && c[1].id == 'g' && c[2].id == 'b':
			return djpeg.ColorSpaceBigGamutRGB
		case i.sawJFIF:
			return djpeg.ColorSpaceYCbCr
		case i.SawAdobe && i.adobeTransform == 0:
			return djpeg.ColorSpaceRGB
		default:
			return djpeg.ColorSpaceYCbCr
		}
	case 4:
		switch {
		case c[0].id == 0x01 && c[1].id == 0x02 && c[2].id == 0x03 && c[3].id == 0x04:
			return djpeg.ColorSpaceYCCK
		case c[0].id == 'C' && c[1].id == 'M' && c[2].id == 'Y' && c[3].id == 'K':
			return djpeg.ColorSpaceCMYK
		case i.SawAdobe && i.adobeTransform == 0:
			return djpeg.ColorSpaceCMYK
		case i.SawAdobe:
			return djpeg.ColorSpaceYCCK
		default:
			return djpeg.ColorSpaceCMYK
		}
	default:
		return djpeg.ColorSpaceUnknown
	}
}

// NativeFormat returns the raster format a decode with default options would
// produce for this image (Gray8, RGB24 or CMYK32).
func (i *Info) NativeFormat() (djpeg.PixelFormat, error) {
	switch len(i.Components) {
	case 1:
		return djpeg.PixelFormatGray8, nil
	case 3:
		return djpeg.PixelFormatRGB24, nil
	case 4:
		return djpeg.PixelFormatCMYK32, nil
	default:
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: %d-component JPEG", djpeg.ErrUnsupported, len(i.Components))
	}
}

func colorSpaceOfFormat(f djpeg.PixelFormat) djpeg.ColorSpace {
	switch f {
	case djpeg.PixelFormatGray8:
		return djpeg.ColorSpaceGray
	case djpeg.PixelFormatRGB24:
		return djpeg.ColorSpaceRGB
	case djpeg.PixelFormatCMYK32:
		return djpeg.ColorSpaceCMYK
	default:
		return djpeg.ColorSpaceUnknown
	}
}

// PlanFormat decides the output pixel format for a decode of this image under
// the given djpeg options, or fails with djpeg.ErrUnsupported when the
// requested combination cannot be produced by a non-djpeg backend.
func (i *Info) PlanFormat(o *djpeg.Options) (djpeg.PixelFormat, error) {
	if err := checkPortableOptions(o); err != nil {
		return djpeg.PixelFormatUnknown, err
	}
	native, err := i.NativeFormat()
	if err != nil {
		return djpeg.PixelFormatUnknown, err
	}
	if i.Precision != 8 {
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: %d-bit sample precision", djpeg.ErrUnsupported, i.Precision)
	}
	switch i.frameMarkerValue {
	case 0xC0, 0xC1, 0xC2, 0xC9, 0xCA:
	default:
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: SOF marker 0x%02X", djpeg.ErrUnsupported, i.frameMarkerValue)
	}
	if inCS := i.inputColorSpace(); inCS == djpeg.ColorSpaceBigGamutYCbCr || inCS == djpeg.ColorSpaceBigGamutRGB {
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: input color space %s", djpeg.ErrUnsupported, inCS)
	}
	var want djpeg.PixelFormat
	switch o.OutputColorSpace {
	case djpeg.ColorSpaceUnknown:
		want = native
	case djpeg.ColorSpaceGray:
		want = djpeg.PixelFormatGray8
	case djpeg.ColorSpaceRGB:
		want = djpeg.PixelFormatRGB24
	case djpeg.ColorSpaceCMYK:
		want = djpeg.PixelFormatCMYK32
	default:
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: output color space %s", djpeg.ErrUnsupported, o.OutputColorSpace)
	}
	switch {
	case want == native:
	case native == djpeg.PixelFormatCMYK32 || want == djpeg.PixelFormatCMYK32:
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: converting %s to %s", djpeg.ErrUnsupported, native, want)
	}
	return want, nil
}

// checkPortableOptions rejects options that change the decoded data layout or
// semantics in ways only the pure-Go djpeg backend implements. Pure quality
// knobs (IDCT method, upsampling, compatibility profile, ...) are ignored.
func checkPortableOptions(o *djpeg.Options) error {
	if o.MaxMemoryBytes < 0 {
		return fmt.Errorf("%w: max memory must be non-negative", djpeg.ErrInvalidOption)
	}
	if o.ScaleNumerator < 0 || o.ScaleDenominator < 0 || (o.ScaleNumerator == 0) != (o.ScaleDenominator == 0) {
		return fmt.Errorf("%w: scale must be positive", djpeg.ErrInvalidOption)
	}
	var bad []string
	if o.RawDataOut {
		bad = append(bad, "raw data output")
	}
	if o.ScaleNumerator != 0 && o.ScaleNumerator != o.ScaleDenominator {
		bad = append(bad, "scaling")
	}
	if o.QuantizeColors || len(o.Colormap) > 0 {
		bad = append(bad, "color quantization")
	}
	if o.InputColorSpace != djpeg.InputAuto {
		bad = append(bad, "input color space override")
	}
	if o.ColorTransform != djpeg.ColorTransformDefault {
		bad = append(bad, "color transform override")
	}
	if o.OutputGamma != 0 && o.OutputGamma != 1 {
		bad = append(bad, "output gamma")
	}
	if len(o.SavedMarkers) > 0 || len(o.MarkerProcessors) > 0 {
		bad = append(bad, "marker hooks")
	}
	if o.ProgressMonitor != nil {
		bad = append(bad, "progress monitor")
	}
	if len(bad) > 0 {
		return fmt.Errorf("%w: option(s) not supported by this backend: %v", djpeg.ErrUnsupported, bad)
	}
	return nil
}

// config builds the djpeg.Config for a decode that produces format f.
func (i *Info) Config(f djpeg.PixelFormat) djpeg.Config {
	ch := f.Channels()
	return djpeg.Config{
		Width:            i.Width,
		Height:           i.Height,
		ImageWidth:       i.Width,
		ImageHeight:      i.Height,
		Components:       ch,
		Stride:           i.Width * ch,
		PixelFormat:      f,
		ColorSpace:       colorSpaceOfFormat(f),
		InputComponents:  len(i.Components),
		InputColorSpace:  i.inputColorSpace(),
		DataPrecision:    i.Precision,
		MaxHSampFactor:   i.maxH,
		MaxVSampFactor:   i.maxV,
		Baseline:         i.baseline,
		Progressive:      i.progressive,
		Arithmetic:       i.Arithmetic,
		HasMultipleScans: i.progressive,
		InputComplete:    true,
		SawJFIFMarker:    i.sawJFIF,
		JFIFMajorVersion: i.jfifMajor,
		JFIFMinorVersion: i.jfifMinor,
		DensityUnit:      i.densityUnit,
		XDensity:         i.xDensity,
		YDensity:         i.yDensity,
		SawAdobeMarker:   i.SawAdobe,
		AdobeTransform:   i.adobeTransform,
	}
}

// Merge returns the configured defaults followed by the per-call options.
func Merge(defaults, opts []djpeg.Option) []djpeg.Option {
	if len(defaults) == 0 {
		return opts
	}
	out := make([]djpeg.Option, 0, len(defaults)+len(opts))
	out = append(out, defaults...)
	return append(out, opts...)
}

// ResolveOptions applies options onto a zero djpeg.Options value.
func ResolveOptions(opts []djpeg.Option) djpeg.Options {
	var o djpeg.Options
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	return o
}

// ReadAll buffers a JPEG input so that several decoders can replay it.
func ReadAll(r io.Reader) ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: nil reader", djpeg.ErrInvalidJPEG)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("%w: read JPEG input: %v", djpeg.ErrInvalidJPEG, err)
	}
	return data, nil
}
