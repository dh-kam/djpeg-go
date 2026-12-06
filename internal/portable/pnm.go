package portable

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"

	djpeg "github.com/dh-kam/djpeg-go"
)

// ParsePNM decodes a binary (P5 or P6) 8-bit PGM/PPM stream.
func ParsePNM(data []byte) (*djpeg.Raster, error) {
	br := &pnmReader{data: data}
	magic, err := br.token()
	if err != nil {
		return nil, err
	}
	var format djpeg.PixelFormat
	switch magic {
	case "P5":
		format = djpeg.PixelFormatGray8
	case "P6":
		format = djpeg.PixelFormatRGB24
	default:
		return nil, fmt.Errorf("portable: unsupported PNM magic %q", magic)
	}
	var vals [3]int
	for i := range vals {
		tok, err := br.token()
		if err != nil {
			return nil, err
		}
		v, err := strconv.Atoi(tok)
		if err != nil || v <= 0 {
			return nil, fmt.Errorf("portable: bad PNM header value %q", tok)
		}
		vals[i] = v
	}
	w, h, maxval := vals[0], vals[1], vals[2]
	if maxval != 255 {
		return nil, fmt.Errorf("portable: unsupported PNM maxval %d", maxval)
	}
	// Exactly one whitespace byte separates the header from the samples.
	if br.pos >= len(br.data) {
		return nil, errors.New("portable: truncated PNM header")
	}
	br.pos++
	ch := format.Channels()
	if w > (1<<31-1)/ch/h {
		return nil, errors.New("portable: PNM dimensions too large")
	}
	need := w * h * ch
	if len(data)-br.pos < need {
		return nil, fmt.Errorf("portable: truncated PNM pixel data: have %d bytes, need %d", len(data)-br.pos, need)
	}
	out := djpeg.NewRaster(w, h, format)
	copy(out.Pix, data[br.pos:br.pos+need])
	return out, nil
}

type pnmReader struct {
	data []byte
	pos  int
}

// token returns the next whitespace separated header token, skipping # comments.
func (r *pnmReader) token() (string, error) {
	for r.pos < len(r.data) {
		c := r.data[r.pos]
		switch {
		case c == '#':
			for r.pos < len(r.data) && r.data[r.pos] != '\n' {
				r.pos++
			}
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			r.pos++
		default:
			start := r.pos
			for r.pos < len(r.data) && !bytes.ContainsRune([]byte(" \t\r\n"), rune(r.data[r.pos])) {
				r.pos++
			}
			return string(r.data[start:r.pos]), nil
		}
	}
	return "", errors.New("portable: truncated PNM header")
}

// RawRasterFromBytes wraps tightly packed samples in a Raster.
func RawRasterFromBytes(data []byte, w, h int, format djpeg.PixelFormat) (*djpeg.Raster, error) {
	ch := format.Channels()
	if w <= 0 || h <= 0 || ch <= 0 {
		return nil, fmt.Errorf("portable: invalid raw %s dimensions %dx%d", format, w, h)
	}
	maxInt := int(^uint(0) >> 1)
	if w > maxInt/ch || h > maxInt/(w*ch) {
		return nil, fmt.Errorf("portable: raw %s dimensions %dx%d overflow", format, w, h)
	}
	need := w * h * ch
	if len(data) < need {
		return nil, fmt.Errorf("portable: truncated raw %s data: have %d bytes, need %d", format, len(data), need)
	}
	out := djpeg.NewRaster(w, h, format)
	copy(out.Pix, data[:need])
	return out, nil
}
