package output

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	maxPPMMapPixels     = 16 << 20 // 16M pixels safety cap for -map PPM files
	maxPPMCommentBytes  = 1 << 20  // 1 MiB comment line cap
	maxPPMHeaderSkipped = 4 << 20  // 4 MiB cumulative whitespace/comment cap
	maxPPMHeaderDigits  = 10       // max decimal digits for header integer
)

type ppmStream struct {
	br        *bufio.Reader
	skipped   int
	skipLimit int
}

func (p *ppmStream) skipByte() error {
	p.skipped++
	if p.skipLimit > 0 && p.skipped > p.skipLimit {
		return fmt.Errorf("PPM header/comments exceed maximum skipped length")
	}
	return nil
}

// ReadColorMap reads a color map from an external file (GIF or PPM format).
// This is used by the "-map" option to specify a target palette for
// color quantization. It returns a Colormap with the unique colors found.
//
// The file format is auto-detected from the first byte:
//   - 'G': GIF file (global colormap is extracted)
//   - 'P': PPM file (unique pixels are collected)
func ReadColorMap(r io.Reader) (*Colormap, error) {
	return ReadColorMapWithLimit(r, 0)
}

// ReadColorMapWithLimit is ReadColorMap with an optional input byte ceiling
// (0 means no additional byte limit beyond format safety caps).
func ReadColorMapWithLimit(r io.Reader, maxBytes int64) (*Colormap, error) {
	if r == nil {
		return nil, fmt.Errorf("reading color map: nil reader")
	}
	var src io.Reader = r
	var lr *limitMapReader
	if maxBytes > 0 {
		lr = &limitMapReader{r: r, limit: maxBytes}
		src = lr
	}
	br := bufio.NewReader(src)

	// Peek at the first byte to determine format
	firstByte, err := br.ReadByte()
	if err != nil {
		if lr != nil && lr.exceeded {
			return nil, fmt.Errorf("color map exceeds memory limit %d bytes", maxBytes)
		}
		return nil, fmt.Errorf("reading color map: %w", err)
	}

	var cm *Colormap
	switch firstByte {
	case 'G':
		cm, err = readGIFColormap(br)
	case 'P':
		cm, err = readPPMColormap(br)
	default:
		return nil, fmt.Errorf("unrecognized color map file format (expected GIF or PPM)")
	}
	if err != nil && lr != nil && lr.exceeded {
		return nil, fmt.Errorf("color map exceeds memory limit %d bytes", maxBytes)
	}
	return cm, err
}

type limitMapReader struct {
	r        io.Reader
	limit    int64
	read     int64
	exceeded bool
}

func (l *limitMapReader) Read(p []byte) (int, error) {
	if l.read >= l.limit {
		var probe [1]byte
		n, err := l.r.Read(probe[:])
		if n > 0 {
			l.exceeded = true
			return 0, fmt.Errorf("color map exceeds memory limit %d bytes", l.limit)
		}
		return 0, err
	}
	if int64(len(p)) > l.limit-l.read {
		p = p[:l.limit-l.read]
	}
	n, err := l.r.Read(p)
	l.read += int64(n)
	return n, err
}

// readGIFColormap extracts the global colormap from a GIF file.
func readGIFColormap(br *bufio.Reader) (*Colormap, error) {
	// Read rest of GIF header: "IF87a" or "IF89a"
	var header [5]byte
	if _, err := io.ReadFull(br, header[:]); err != nil {
		return nil, fmt.Errorf("reading GIF header: %w", err)
	}
	if header[0] != 'I' || header[1] != 'F' {
		return nil, fmt.Errorf("invalid GIF header")
	}

	// Read Logical Screen Descriptor (7 bytes)
	var lsd [7]byte
	if _, err := io.ReadFull(br, lsd[:]); err != nil {
		return nil, fmt.Errorf("reading GIF screen descriptor: %w", err)
	}

	// Check for global color table
	hasGCT := lsd[4]&0x80 != 0
	if !hasGCT {
		return nil, fmt.Errorf("GIF has no global color table")
	}

	gctSize := 2 << (lsd[4] & 0x07)
	mapR := make([]uint8, gctSize)
	mapG := make([]uint8, gctSize)
	mapB := make([]uint8, gctSize)

	var rgb [3]byte
	for i := 0; i < gctSize; i++ {
		if _, err := io.ReadFull(br, rgb[:]); err != nil {
			return nil, fmt.Errorf("reading GIF colormap entry %d: %w", i, err)
		}
		mapR[i] = rgb[0]
		mapG[i] = rgb[1]
		mapB[i] = rgb[2]
	}

	return &Colormap{
		Maps:      [][]uint8{mapR, mapG, mapB},
		NumColors: gctSize,
		RGBSource: true,
	}, nil
}

// readPPMColormap reads a PPM file and collects all unique pixel colors.
func readPPMColormap(br *bufio.Reader) (*Colormap, error) {
	// Read the format character after 'P'
	fmtChar, err := br.ReadByte()
	if err != nil {
		return nil, fmt.Errorf("reading PPM format: %w", err)
	}
	if fmtChar != '3' && fmtChar != '6' {
		return nil, fmt.Errorf("unsupported PPM format P%c", fmtChar)
	}

	ps := &ppmStream{br: br, skipLimit: maxPPMHeaderSkipped}
	w, err := ps.readPBMInteger()
	if err != nil {
		return nil, err
	}
	h, err := ps.readPBMInteger()
	if err != nil {
		return nil, err
	}
	maxval, err := ps.readPBMInteger()
	if err != nil {
		return nil, err
	}

	if w <= 0 || h <= 0 || maxval <= 0 {
		return nil, fmt.Errorf("invalid PPM dimensions or maxval")
	}
	if maxval != 255 {
		return nil, fmt.Errorf("PPM maxval %d not supported (only 255)", maxval)
	}
	if w > maxPPMMapPixels/h {
		return nil, fmt.Errorf("PPM colormap dimensions %dx%d exceed maximum pixel count", w, h)
	}
	totalPixels := w * h

	// Collect unique colors (at most 256 allowed in a palette).
	colorSet := make(map[[3]uint8]bool, 256)
	var mapR, mapG, mapB []uint8

	switch fmtChar {
	case '3': // text PPM
		if err := ps.skipPBMWhitespaceAndComments(); err != nil {
			return nil, err
		}
		// Reset skipped counter for pixel body and allow proportional separator
		// bytes (up to 4 MiB + 4 bytes/sample) so valid >1.33M-pixel P3 maps succeed.
		ps.skipped = 0
		ps.skipLimit = maxPPMHeaderSkipped + totalPixels*12
		for i := 0; i < totalPixels; i++ {
			r, err := ps.readPBMInteger()
			if err != nil || r < 0 || r > 255 {
				return nil, fmt.Errorf("invalid PPM text data")
			}
			g, err := ps.readPBMInteger()
			if err != nil || g < 0 || g > 255 {
				return nil, fmt.Errorf("invalid PPM text data")
			}
			b, err := ps.readPBMInteger()
			if err != nil || b < 0 || b > 255 {
				return nil, fmt.Errorf("invalid PPM text data")
			}
			key := [3]uint8{uint8(r), uint8(g), uint8(b)}
			if !colorSet[key] {
				if len(mapR) >= 256 {
					return nil, fmt.Errorf("PPM colormap has more than 256 unique colors")
				}
				colorSet[key] = true
				mapR = append(mapR, key[0])
				mapG = append(mapG, key[1])
				mapB = append(mapB, key[2])
			}
		}

	case '6': // raw PPM: exactly one whitespace byte separates maxval from binary pixel data
		sep, err := br.ReadByte()
		if err != nil {
			return nil, fmt.Errorf("reading PPM header separator: %w", err)
		}
		if sep != ' ' && sep != '\t' && sep != '\n' && sep != '\r' {
			return nil, fmt.Errorf("expected whitespace after PPM maxval, got %q", sep)
		}
		var rgb [3]byte
		for i := 0; i < totalPixels; i++ {
			if _, err := io.ReadFull(br, rgb[:]); err != nil {
				return nil, fmt.Errorf("reading PPM pixel data: %w", err)
			}
			key := [3]uint8{rgb[0], rgb[1], rgb[2]}
			if !colorSet[key] {
				if len(mapR) >= 256 {
					return nil, fmt.Errorf("PPM colormap has more than 256 unique colors")
				}
				colorSet[key] = true
				mapR = append(mapR, key[0])
				mapG = append(mapG, key[1])
				mapB = append(mapB, key[2])
			}
		}
	}

	if len(mapR) == 0 {
		return nil, fmt.Errorf("PPM colormap contains no colors")
	}

	return &Colormap{
		Maps:      [][]uint8{mapR, mapG, mapB},
		NumColors: len(mapR),
		RGBSource: true,
	}, nil
}

func (p *ppmStream) skipPPMComment() error {
	for n := 0; n < maxPPMCommentBytes; n++ {
		if err := p.skipByte(); err != nil {
			return err
		}
		b, err := p.br.ReadByte()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if b == '\n' {
			return nil
		}
	}
	return fmt.Errorf("PPM comment exceeds maximum length")
}

// readPBMInteger reads an unsigned decimal integer from a PBM/PPM stream,
// skipping comments and whitespace.
func (p *ppmStream) readPBMInteger() (int, error) {
	// Skip whitespace and comments
	for {
		b, err := p.br.ReadByte()
		if err != nil {
			return 0, err
		}
		if b == '#' {
			if err := p.skipPPMComment(); err != nil {
				return 0, err
			}
			continue
		}
		if b >= '0' && b <= '9' {
			_ = p.br.UnreadByte()
			break
		}
		if b == ' ' || b == '\t' || b == '\n' || b == '\r' {
			if err := p.skipByte(); err != nil {
				return 0, err
			}
			continue
		}
		return 0, fmt.Errorf("unexpected character %q in PPM header", b)
	}

	// Read digits (bounded)
	var digits strings.Builder
	for {
		b, err := p.br.ReadByte()
		if err != nil {
			if err == io.EOF {
				break
			}
			return 0, err
		}
		if b >= '0' && b <= '9' {
			if digits.Len() >= maxPPMHeaderDigits {
				return 0, fmt.Errorf("integer in PPM header too long")
			}
			digits.WriteByte(b)
		} else {
			_ = p.br.UnreadByte()
			break
		}
	}

	if digits.Len() == 0 {
		return 0, fmt.Errorf("expected integer in PPM header")
	}
	return strconv.Atoi(digits.String())
}

func (p *ppmStream) skipPBMWhitespaceAndComments() error {
	for {
		b, err := p.br.ReadByte()
		if err != nil {
			return err
		}
		if b == '#' {
			if err := p.skipPPMComment(); err != nil {
				return err
			}
			continue
		}
		if b == ' ' || b == '\t' || b == '\n' || b == '\r' {
			if err := p.skipByte(); err != nil {
				return err
			}
			continue
		}
		return p.br.UnreadByte()
	}
}
