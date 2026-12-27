// Package portable holds the pure-Go pieces shared by the non-djpeg JPEG
// backends: header scanning, output-format planning, raster conversion and PNM
// parsing. It has no os/exec dependency.
package portable

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"math"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/internal/domain"
)

// Info is the subset of JPEG header metadata the non-djpeg backends need.
// It is gathered by a small pure-Go marker scan so that Decoder.DecodeConfig
// reports the same metadata (Adobe APP14, component count, ...) for every
// backend without having to run the backend itself.
type Info struct {
	Width, Height int
	Precision     int
	Components    []jpegComponent

	baseline         bool
	progressive      bool
	Arithmetic       bool
	hasMultipleScans bool
	hasColorXform    bool
	hasPseudoSOS     bool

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

	// Go stdlib image/jpeg tracking (includes short JFIF, non-JFIF APP0 reset,
	// and post-SOS APP0/APP14 markers that image/jpeg parses before evaluating
	// isRGB/applyBlack).
	stdlibSawJFIF        bool
	stdlibSawAdobe       bool
	stdlibAdobeTransform uint8
	hasDuplicateCompID   bool
}

type jpegComponent struct {
	id   byte
	h, v int
}

// ComponentSampling returns the horizontal and vertical sampling factors for
// component idx, or (1, 1) if out of range.
func (i *Info) ComponentSampling(idx int) (h, v int) {
	if i == nil || idx < 0 || idx >= len(i.Components) {
		return 1, 1
	}
	return i.Components[idx].h, i.Components[idx].v
}

// HasDuplicateComponentID reports whether SOF contained repeated component IDs.
func (i *Info) HasDuplicateComponentID() bool {
	return i != nil && i.hasDuplicateCompID
}

// InputColorSpace returns the libjpeg-inferred input color space.
func (i *Info) InputColorSpace() djpeg.ColorSpace {
	if i == nil {
		return djpeg.ColorSpaceUnknown
	}
	return i.inputColorSpace()
}

// Scan walks the marker segments up to the first SOS (or EOI) and
// extracts frame, JFIF and Adobe information, then scans any post-SOS markers
// before EOI to detect markers that Go's image/jpeg would interpret differently.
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
		case m == 0x00 || m == 0x01 || (m >= 0xD0 && m <= 0xD7):
			// Stuffed zero, TEM, RSTn: no payload.
			continue
		case m == 0xD8: // Duplicate SOI
			return nil, fmt.Errorf("%w: unexpected duplicate SOI marker", djpeg.ErrInvalidJPEG)
		case m == 0xD9: // EOI
			if !info.haveFrameHeader {
				return nil, fmt.Errorf("%w: EOI before frame header", djpeg.ErrInvalidJPEG)
			}
			return nil, fmt.Errorf("%w: SOF without SOS before EOI", djpeg.ErrInvalidJPEG)
		case m == 0xC8 || m == 0xDE || m == 0xDF:
			// JPG, DHP, EXP are unsupported markers (reject before length parsing, matching marker).
			return nil, fmt.Errorf("%w: unsupported marker 0xFF%02X", djpeg.ErrUnsupported, m)
		case m < 0xC0:
			return nil, fmt.Errorf("%w: reserved marker 0xFF%02X", djpeg.ErrInvalidJPEG, m)
		}
		if len(data)-pos < 2 {
			return nil, fmt.Errorf("%w: truncated marker 0xFF%02X", djpeg.ErrInvalidJPEG, m)
		}
		length := int(data[pos])<<8 | int(data[pos+1])
		if length < 2 || length > len(data)-pos {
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
		case m == 0xF8: // LSE / JPG8
			if !info.haveFrameHeader {
				return nil, fmt.Errorf("%w: LSE before frame header", djpeg.ErrInvalidJPEG)
			}
			if len(payload) >= 1 && payload[0] == 0x0D {
				info.hasColorXform = true
			}
		case m == 0xDA: // SOS
			if !info.haveFrameHeader {
				return nil, fmt.Errorf("%w: SOS before frame header", djpeg.ErrInvalidJPEG)
			}
			if len(payload) < 4 {
				return nil, fmt.Errorf("%w: truncated SOS segment", djpeg.ErrInvalidJPEG)
			}
			ns := int(payload[0])
			if len(payload) != 1+2*ns+3 {
				return nil, fmt.Errorf("%w: bad SOS length %d for %d components", djpeg.ErrInvalidJPEG, len(payload), ns)
			}
			if ns == 0 {
				if !info.progressive {
					return nil, fmt.Errorf("%w: pseudo-SOS in non-progressive JPEG", djpeg.ErrInvalidJPEG)
				}
				info.hasPseudoSOS = true
				continue
			}
			if ns > domain.MaxCompsInScan || ns > len(info.Components) {
				return nil, fmt.Errorf("%w: bad SOS component count %d", djpeg.ErrInvalidJPEG, ns)
			}
			if ns < len(info.Components) {
				info.hasMultipleScans = true
			}
			if err := info.scanPostSOS(data[pos:]); err != nil {
				return nil, err
			}
			return info, nil
		}
	}
}

// scanPostSOS inspects inter-scan and post-scan markers up to EOI without
// allocating, so stdlibSawJFIF / stdlibSawAdobe / hasColorXform / duplicate SOF
// reflect what Go's image/jpeg will observe during full decoding.
func (i *Info) scanPostSOS(rem []byte) error {
	pos := 0
	for pos < len(rem) {
		idx := bytes.IndexByte(rem[pos:], 0xFF)
		if idx < 0 {
			return nil
		}
		pos += idx
		for pos < len(rem) && rem[pos] == 0xFF {
			pos++
		}
		if pos >= len(rem) {
			return nil
		}
		m := rem[pos]
		pos++
		switch {
		case m == 0x00 || m == 0x01 || (m >= 0xD0 && m <= 0xD7):
			continue
		case m == 0xD9: // EOI
			return nil
		case m == 0xD8: // Duplicate SOI
			return fmt.Errorf("%w: unexpected duplicate SOI marker", djpeg.ErrInvalidJPEG)
		case m == 0xC8 || m == 0xDE || m == 0xDF:
			return fmt.Errorf("%w: unsupported marker 0xFF%02X", djpeg.ErrUnsupported, m)
		case m < 0xC0:
			continue
		}
		if len(rem)-pos < 2 {
			return nil
		}
		length := int(rem[pos])<<8 | int(rem[pos+1])
		if length < 2 || length > len(rem)-pos {
			return nil
		}
		payload := rem[pos+2 : pos+length]
		pos += length
		switch {
		case isSOF(m):
			return fmt.Errorf("%w: duplicate SOF marker after SOS", djpeg.ErrInvalidJPEG)
		case m == 0xE0:
			if len(payload) >= 5 {
				i.stdlibSawJFIF = string(payload[:5]) == "JFIF\x00"
			}
		case m == 0xEE:
			if len(payload) >= 12 && string(payload[:5]) == "Adobe" {
				i.stdlibSawAdobe = true
				i.stdlibAdobeTransform = payload[11]
			}
		case m == 0xF8:
			if len(payload) >= 1 && payload[0] == 0x0D {
				i.hasColorXform = true
			}
		}
	}
	return nil
}

// ScanReader streams marker segments from r up to the first non-pseudo SOS (or
// EOI) without buffering the entropy-coded image body, capping total bytes read
// to limit (when limit > 0) and checking ctx cooperatively.
func ScanReader(ctx context.Context, r io.Reader, limit int64) (*Info, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if r == nil {
		return nil, fmt.Errorf("%w: nil reader", djpeg.ErrInvalidJPEG)
	}
	var src io.Reader = r
	if ctx != nil && ctx.Done() != nil {
		src = ctxReader{ctx: ctx, r: r}
	}
	cr := &countingReader{r: src, limit: limit}
	br := bufio.NewReaderSize(cr, 4096)

	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return nil, mapScanReadErr(ctx, err, cr)
	}
	if hdr[0] != 0xFF || hdr[1] != 0xD8 {
		return nil, fmt.Errorf("%w: missing SOI marker", djpeg.ErrInvalidJPEG)
	}

	info := &Info{}
	var lenBuf [2]byte
	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		var b byte
		for {
			var err error
			b, err = br.ReadByte()
			if err != nil {
				return nil, mapScanReadErr(ctx, err, cr)
			}
			if b == 0xFF {
				break
			}
		}
		for b == 0xFF {
			var err error
			b, err = br.ReadByte()
			if err != nil {
				return nil, mapScanReadErr(ctx, err, cr)
			}
		}
		m := b
		switch {
		case m == 0x00 || m == 0x01 || (m >= 0xD0 && m <= 0xD7):
			continue
		case m == 0xD8:
			return nil, fmt.Errorf("%w: unexpected duplicate SOI marker", djpeg.ErrInvalidJPEG)
		case m == 0xD9:
			if !info.haveFrameHeader {
				return nil, fmt.Errorf("%w: EOI before frame header", djpeg.ErrInvalidJPEG)
			}
			return nil, fmt.Errorf("%w: SOF without SOS before EOI", djpeg.ErrInvalidJPEG)
		case m == 0xC8 || m == 0xDE || m == 0xDF:
			return nil, fmt.Errorf("%w: unsupported marker 0xFF%02X", djpeg.ErrUnsupported, m)
		case m < 0xC0:
			return nil, fmt.Errorf("%w: reserved marker 0xFF%02X", djpeg.ErrInvalidJPEG, m)
		}
		if _, err := io.ReadFull(br, lenBuf[:]); err != nil {
			return nil, mapScanReadErr(ctx, err, cr)
		}
		length := int(lenBuf[0])<<8 | int(lenBuf[1])
		if length < 2 {
			return nil, fmt.Errorf("%w: invalid length %d for marker 0xFF%02X", djpeg.ErrInvalidJPEG, length, m)
		}
		payloadLen := length - 2
		needPayload := isSOF(m) || m == 0xE0 || m == 0xEE || m == 0xF8 || m == 0xDA
		if !needPayload {
			if _, err := io.CopyN(io.Discard, br, int64(payloadLen)); err != nil {
				return nil, mapScanReadErr(ctx, err, cr)
			}
			continue
		}
		if limit > 0 && int64(payloadLen) > limit {
			return nil, fmt.Errorf("%w: header marker payload (%d bytes) exceeds memory limit %d",
				djpeg.ErrMemoryLimit, payloadLen, limit)
		}
		payload := make([]byte, payloadLen)
		if _, err := io.ReadFull(br, payload); err != nil {
			return nil, mapScanReadErr(ctx, err, cr)
		}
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
		case m == 0xF8:
			if !info.haveFrameHeader {
				return nil, fmt.Errorf("%w: LSE before frame header", djpeg.ErrInvalidJPEG)
			}
			if len(payload) >= 1 && payload[0] == 0x0D {
				info.hasColorXform = true
			}
		case m == 0xDA:
			if !info.haveFrameHeader {
				return nil, fmt.Errorf("%w: SOS before frame header", djpeg.ErrInvalidJPEG)
			}
			if len(payload) < 4 {
				return nil, fmt.Errorf("%w: truncated SOS segment", djpeg.ErrInvalidJPEG)
			}
			ns := int(payload[0])
			if len(payload) != 1+2*ns+3 {
				return nil, fmt.Errorf("%w: bad SOS length %d for %d components", djpeg.ErrInvalidJPEG, len(payload), ns)
			}
			if ns == 0 {
				if !info.progressive {
					return nil, fmt.Errorf("%w: pseudo-SOS in non-progressive JPEG", djpeg.ErrInvalidJPEG)
				}
				info.hasPseudoSOS = true
				continue
			}
			if ns > domain.MaxCompsInScan || ns > len(info.Components) {
				return nil, fmt.Errorf("%w: bad SOS component count %d", djpeg.ErrInvalidJPEG, ns)
			}
			if ns < len(info.Components) {
				info.hasMultipleScans = true
			}
			return info, nil
		}
	}
}

type countingReader struct {
	r        io.Reader
	limit    int64
	read     int64
	exceeded bool
}

func (c *countingReader) Read(p []byte) (int, error) {
	if c.limit > 0 && c.read >= c.limit {
		var probe [1]byte
		n, err := c.r.Read(probe[:])
		if n > 0 {
			c.exceeded = true
			return 0, fmt.Errorf("%w: input exceeds memory limit %d bytes", djpeg.ErrMemoryLimit, c.limit)
		}
		return 0, err
	}
	if c.limit > 0 && int64(len(p)) > c.limit-c.read {
		p = p[:c.limit-c.read]
	}
	n, err := c.r.Read(p)
	c.read += int64(n)
	return n, err
}

func mapScanReadErr(ctx context.Context, err error, cr *countingReader) error {
	if cr != nil && cr.exceeded {
		return fmt.Errorf("%w: input exceeds memory limit %d bytes", djpeg.ErrMemoryLimit, cr.limit)
	}
	if ctx != nil {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
	}
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return fmt.Errorf("%w: unexpected end of data before SOS", djpeg.ErrInvalidJPEG)
	}
	return fmt.Errorf("%w: read JPEG header: %w", djpeg.ErrInvalidJPEG, err)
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
	if n < 1 || n > domain.MaxComponents || len(p) != 6+3*n {
		return fmt.Errorf("%w: bad SOF component count %d", djpeg.ErrInvalidJPEG, n)
	}
	if i.Width == 0 || i.Height == 0 {
		return fmt.Errorf("%w: empty image dimensions %dx%d", djpeg.ErrInvalidJPEG, i.Width, i.Height)
	}
	if i.Width > domain.JPEGMaxDimension || i.Height > domain.JPEGMaxDimension {
		return fmt.Errorf("%w: image dimensions %dx%d exceed maximum %d", djpeg.ErrInvalidJPEG, i.Width, i.Height, domain.JPEGMaxDimension)
	}
	comps := make([]jpegComponent, 0, n)
	maxH, maxV := 0, 0
	for c := 0; c < n; c++ {
		off := 6 + 3*c
		comp := jpegComponent{id: p[off], h: int(p[off+1] >> 4), v: int(p[off+1] & 0x0F)}
		qt := int(p[off+2])
		if comp.h == 0 || comp.h > domain.MaxSampFactor || comp.v == 0 || comp.v > domain.MaxSampFactor {
			return fmt.Errorf("%w: invalid sampling factors for component %d", djpeg.ErrInvalidJPEG, c)
		}
		if qt >= domain.NumQuantTbls {
			return fmt.Errorf("%w: invalid quantization table selector %d for component %d", djpeg.ErrInvalidJPEG, qt, c)
		}
		for prev := 0; prev < len(comps); prev++ {
			if comps[prev].id == comp.id {
				i.hasDuplicateCompID = true
				break
			}
		}
		if comp.h > maxH {
			maxH = comp.h
		}
		if comp.v > maxV {
			maxV = comp.v
		}
		comps = append(comps, comp)
	}
	i.Components = comps
	i.maxH = maxH
	i.maxV = maxV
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
	// Go's image/jpeg accepts len >= 5 and overwrites d.jfif on every APP0 >= 5.
	if len(p) >= 5 {
		i.stdlibSawJFIF = string(p[:5]) == "JFIF\x00"
	}
	// "JFIF\0" + major, minor, unit, xdens(2), ydens(2)
	// Keep the last valid JFIF APP0 marker to match libjpeg's marker reader.
	if len(p) < 14 || string(p[:5]) != "JFIF\x00" {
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
	i.stdlibSawAdobe = true
	i.stdlibAdobeTransform = p[11]
}

// inputColorSpace mirrors libjpeg's default_decompress_parms() inference via
// the shared domain heuristic, including libjpeg's duplicate-ID rewriting.
func (i *Info) inputColorSpace() djpeg.ColorSpace {
	var idsBuf [4]int
	var ids []int
	if len(i.Components) <= len(idsBuf) {
		for idx, c := range i.Components {
			id := int(c.id)
			for prev := 0; prev < idx; prev++ {
				if id == idsBuf[prev] {
					maxID := idsBuf[0]
					for j := 1; j < idx; j++ {
						if idsBuf[j] > maxID {
							maxID = idsBuf[j]
						}
					}
					id = maxID + 1
					break
				}
			}
			idsBuf[idx] = id
		}
		ids = idsBuf[:len(i.Components)]
	}
	switch domain.InferJPEGColorSpace(ids, i.sawJFIF, i.SawAdobe, i.adobeTransform) {
	case domain.CSGrayScale:
		return djpeg.ColorSpaceGray
	case domain.CSRGB:
		return djpeg.ColorSpaceRGB
	case domain.CSYCbCr:
		return djpeg.ColorSpaceYCbCr
	case domain.CSCMYK:
		return djpeg.ColorSpaceCMYK
	case domain.CSYCCK:
		return djpeg.ColorSpaceYCCK
	case domain.CSBGRGB:
		return djpeg.ColorSpaceBigGamutRGB
	case domain.CSBGYCC:
		return djpeg.ColorSpaceBigGamutYCbCr
	default:
		return djpeg.ColorSpaceUnknown
	}
}

// NativeFormat returns the raster format a decode with default options would
// produce for this image (Gray8, RGB24 or CMYK32).
func (i *Info) NativeFormat() (djpeg.PixelFormat, error) {
	if i == nil {
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: nil header info", djpeg.ErrInvalidOption)
	}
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

// StdlibColorSpaceConflict reports whether Go's image/jpeg infers a different
// input color space than libjpeg / domain.InferJPEGColorSpace for this image.
func (i *Info) StdlibColorSpaceConflict() bool {
	if i == nil {
		return false
	}
	return i.stdlibColorSpace() != i.inputColorSpace()
}

// Progressive reports whether the frame uses progressive mode.
func (i *Info) Progressive() bool {
	return i != nil && i.progressive
}

func (i *Info) stdlibColorSpace() djpeg.ColorSpace {
	if i == nil || i.hasDuplicateCompID {
		return djpeg.ColorSpaceUnknown
	}
	switch len(i.Components) {
	case 1:
		return djpeg.ColorSpaceGray
	case 3:
		if i.stdlibSawJFIF {
			return djpeg.ColorSpaceYCbCr
		}
		if i.stdlibSawAdobe && i.stdlibAdobeTransform == 0 {
			return djpeg.ColorSpaceRGB
		}
		if i.Components[0].id == 'R' && i.Components[1].id == 'G' && i.Components[2].id == 'B' {
			return djpeg.ColorSpaceRGB
		}
		return djpeg.ColorSpaceYCbCr
	case 4:
		if !i.stdlibSawAdobe {
			return djpeg.ColorSpaceUnknown
		}
		if i.stdlibAdobeTransform != 0 {
			return djpeg.ColorSpaceYCCK
		}
		return djpeg.ColorSpaceCMYK
	default:
		return djpeg.ColorSpaceUnknown
	}
}

// PlanFormat decides the output pixel format for a decode of this image under
// the given djpeg options, or fails with djpeg.ErrUnsupported when the
// requested combination cannot be produced by a non-djpeg backend.
func (i *Info) PlanFormat(o *djpeg.Options) (djpeg.PixelFormat, error) {
	if i == nil || o == nil {
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: nil plan input", djpeg.ErrInvalidOption)
	}
	if err := checkPortableOptions(o); err != nil {
		return djpeg.PixelFormatUnknown, err
	}
	// Check frame marker type before DCT precision bounds so valid 2..7-bit or
	// 13..16-bit lossless JPEGs (SOF3/7/11/15) report ErrUnsupported, matching marker.
	switch i.frameMarkerValue {
	case 0xC0, 0xC1, 0xC2, 0xC9, 0xCA:
	default:
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: SOF marker 0x%02X", djpeg.ErrUnsupported, i.frameMarkerValue)
	}
	if i.Precision < 8 || i.Precision > 12 {
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: invalid %d-bit sample precision", djpeg.ErrInvalidJPEG, i.Precision)
	}
	if i.Precision != 8 {
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: %d-bit sample precision", djpeg.ErrUnsupported, i.Precision)
	}
	if i.hasColorXform {
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: JPEG color transform LSE marker", djpeg.ErrUnsupported)
	}
	if i.hasPseudoSOS {
		return djpeg.PixelFormatUnknown, fmt.Errorf("%w: non-8x8 pseudo-SOS JPEG", djpeg.ErrUnsupported)
	}
	native, err := i.NativeFormat()
	if err != nil {
		return djpeg.PixelFormatUnknown, err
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

// ValidateOptions validates option values that are invalid across all backends
// (returning djpeg.ErrInvalidOption) before checking backend-specific support.
func ValidateOptions(o *djpeg.Options) error {
	if o == nil {
		return fmt.Errorf("%w: nil options", djpeg.ErrInvalidOption)
	}
	if o.MaxMemoryBytes < 0 {
		return fmt.Errorf("%w: max memory must be non-negative", djpeg.ErrInvalidOption)
	}
	if o.ScaleNumerator < 0 || o.ScaleDenominator < 0 || (o.ScaleNumerator == 0) != (o.ScaleDenominator == 0) {
		return fmt.Errorf("%w: scale must be positive", djpeg.ErrInvalidOption)
	}
	if o.OutputGamma != 0 && (o.OutputGamma < 0 || math.IsNaN(o.OutputGamma) || math.IsInf(o.OutputGamma, 0)) {
		return fmt.Errorf("%w: output gamma must be positive and finite", djpeg.ErrInvalidOption)
	}
	if o.IDCT < djpeg.IDCTDefault || o.IDCT > djpeg.IDCTFloat {
		return fmt.Errorf("%w: unknown IDCT method %d", djpeg.ErrInvalidOption, o.IDCT)
	}
	if o.Upsampling < djpeg.UpsamplingDefault || o.Upsampling > djpeg.UpsamplingNearest {
		return fmt.Errorf("%w: unknown upsampling mode %d", djpeg.ErrInvalidOption, o.Upsampling)
	}
	if o.Compatibility < djpeg.CompatibilityDefault || o.Compatibility > djpeg.CompatibilityLibjpegTurbo {
		return fmt.Errorf("%w: unknown compatibility mode %d", djpeg.ErrInvalidOption, o.Compatibility)
	}
	if o.ChromaIDCTScaling < djpeg.ChromaIDCTScalingDefault || o.ChromaIDCTScaling > djpeg.ChromaIDCTScalingDisabled {
		return fmt.Errorf("%w: unknown chroma IDCT scaling mode %d", djpeg.ErrInvalidOption, o.ChromaIDCTScaling)
	}
	if o.InputColorSpace < djpeg.InputAuto || o.InputColorSpace > djpeg.InputBigGamutYCbCr {
		return fmt.Errorf("%w: unknown input color space %d", djpeg.ErrInvalidOption, o.InputColorSpace)
	}
	if o.OutputColorSpace < djpeg.ColorSpaceUnknown || o.OutputColorSpace > djpeg.ColorSpaceBigGamutYCbCr {
		return fmt.Errorf("%w: unknown output color space %d", djpeg.ErrInvalidOption, o.OutputColorSpace)
	}
	if o.ColorTransform < djpeg.ColorTransformDefault || o.ColorTransform > djpeg.ColorTransformSubtractGreen {
		return fmt.Errorf("%w: unknown color transform %d", djpeg.ErrInvalidOption, o.ColorTransform)
	}
	if o.DitherMode < djpeg.DitherDefault || o.DitherMode > djpeg.DitherFloydSteinberg {
		return fmt.Errorf("%w: unknown dither mode %d", djpeg.ErrInvalidOption, o.DitherMode)
	}
	if o.QuantizationMode < djpeg.QuantizationDefault || o.QuantizationMode > djpeg.QuantizationOnePass {
		return fmt.Errorf("%w: unknown quantization mode %d", djpeg.ErrInvalidOption, o.QuantizationMode)
	}
	if o.BlockSmoothing < djpeg.BlockSmoothingDefault || o.BlockSmoothing > djpeg.BlockSmoothingDisabled {
		return fmt.Errorf("%w: unknown block smoothing mode %d", djpeg.ErrInvalidOption, o.BlockSmoothing)
	}
	if o.RawDataOut && (o.QuantizeColors || o.Colormap != nil) {
		return fmt.Errorf("%w: raw data output cannot be combined with color quantization", djpeg.ErrInvalidOption)
	}
	if o.QuantizeColors || o.Colormap != nil {
		if o.DesiredNumColors < 0 || o.DesiredNumColors == 1 || o.DesiredNumColors > 256 {
			return fmt.Errorf("%w: desired colors must be 0 or 2..256, got %d", djpeg.ErrInvalidOption, o.DesiredNumColors)
		}
		if o.Colormap != nil {
			if len(o.Colormap) == 0 {
				return fmt.Errorf("%w: colormap must not be empty", djpeg.ErrInvalidOption)
			}
			if len(o.Colormap) > 256 {
				return fmt.Errorf("%w: colormap has %d entries (max 256)", djpeg.ErrInvalidOption, len(o.Colormap))
			}
			for idx, c := range o.Colormap {
				if c == nil {
					return fmt.Errorf("%w: colormap entry %d is nil", djpeg.ErrInvalidOption, idx)
				}
			}
		}
	}
	for _, sm := range o.SavedMarkers {
		if !validMarkerCode(sm.Code) {
			return fmt.Errorf("%w: unsupported marker code 0x%02X", djpeg.ErrInvalidOption, sm.Code)
		}
	}
	for _, mp := range o.MarkerProcessors {
		if !validMarkerCode(mp.Code) {
			return fmt.Errorf("%w: unsupported marker code 0x%02X", djpeg.ErrInvalidOption, mp.Code)
		}
		if mp.Processor == nil {
			return fmt.Errorf("%w: nil marker processor for 0x%02X", djpeg.ErrInvalidOption, mp.Code)
		}
	}
	return nil
}

func validMarkerCode(code int) bool {
	return code == djpeg.MarkerCOM || (code >= djpeg.MarkerAPP0 && code <= djpeg.MarkerAPP0+15)
}

// checkPortableOptions rejects options that change the decoded data layout or
// semantics in ways only the pure-Go djpeg backend implements. Pure quality
// knobs (IDCT method, upsampling, compatibility profile, ...) are ignored.
func checkPortableOptions(o *djpeg.Options) error {
	if err := ValidateOptions(o); err != nil {
		return err
	}
	var bad []string
	if o.RawDataOut {
		bad = append(bad, "raw data output")
	}
	if o.BufferedImage {
		bad = append(bad, "buffered image")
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

// Config builds the djpeg.Config for a decode that produces format f.
func (i *Info) Config(f djpeg.PixelFormat) djpeg.Config {
	if i == nil {
		return djpeg.Config{}
	}
	ch := f.Channels()
	jfifMajor, jfifMinor := i.jfifMajor, i.jfifMinor
	xDensity, yDensity := i.xDensity, i.yDensity
	if !i.sawJFIF {
		jfifMajor, jfifMinor = 1, 1
		xDensity, yDensity = 1, 1
	}
	return djpeg.Config{
		Width:             i.Width,
		Height:            i.Height,
		ImageWidth:        i.Width,
		ImageHeight:       i.Height,
		Components:        ch,
		Stride:            i.Width * ch,
		PixelFormat:       f,
		ColorSpace:        colorSpaceOfFormat(f),
		InputComponents:   len(i.Components),
		InputColorSpace:   i.inputColorSpace(),
		DataPrecision:     i.Precision,
		MaxHSampFactor:    i.maxH,
		MaxVSampFactor:    i.maxV,
		MinDCTHScaledSize: domain.DCTSize,
		MinDCTVScaledSize: domain.DCTSize,
		BlockSize:         domain.DCTSize,
		ScaleNum:          1,
		ScaleDenom:        1,
		OutputGamma:       1.0,
		Baseline:          i.baseline,
		Progressive:       i.progressive,
		Arithmetic:        i.Arithmetic,
		HasMultipleScans:  i.progressive || i.hasMultipleScans,
		InputComplete:     true,
		SawJFIFMarker:     i.sawJFIF,
		JFIFMajorVersion:  jfifMajor,
		JFIFMinorVersion:  jfifMinor,
		DensityUnit:       i.densityUnit,
		XDensity:          xDensity,
		YDensity:          yDensity,
		SawAdobeMarker:    i.SawAdobe,
		AdobeTransform:    i.adobeTransform,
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
	return ReadAllContextLimit(context.Background(), r, 0)
}

// ReadAllContextLimit buffers a JPEG input, stopping if ctx is cancelled or if
// the input exceeds limit bytes (when limit > 0).
func ReadAllContextLimit(ctx context.Context, r io.Reader, limit int64) ([]byte, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if r == nil {
		return nil, fmt.Errorf("%w: nil reader", djpeg.ErrInvalidJPEG)
	}
	var src io.Reader = r
	if ctx != nil && ctx.Done() != nil {
		src = ctxReader{ctx: ctx, r: r}
	}
	if limit > 0 && limit < math.MaxInt64 {
		src = io.LimitReader(src, limit+1)
	}
	data, err := io.ReadAll(src)
	if err != nil {
		if ctx != nil {
			if cerr := ctx.Err(); cerr != nil {
				return nil, cerr
			}
		}
		return nil, fmt.Errorf("%w: read JPEG input: %w", djpeg.ErrInvalidJPEG, err)
	}
	if limit > 0 && int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: input exceeds memory limit %d bytes", djpeg.ErrMemoryLimit, limit)
	}
	return data, nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(p)
	if cerr := c.ctx.Err(); cerr != nil {
		return n, cerr
	}
	return n, err
}
