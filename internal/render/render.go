// Package render turns decoded component planes into output scanlines: it
// upsamples subsampled chroma (replication and the libjpeg "fancy" triangle
// filter) and converts between color spaces (jdsample.c, jdcolor.c).
//
// It is a pure transformation of sample rows. It knows nothing about parsing,
// entropy coding or the decoding session, and depends only on the domain and
// colorconv packages.
package render

import (
	"github.com/dh-kam/djpeg-go/internal/colorconv"
	"github.com/dh-kam/djpeg-go/internal/domain"
)

// rlColorOffset is the offset of sample value 0 in the clamp table.
// Big-gamut YCbCr produces chroma deltas down to -454, so 512 keeps every
// intermediate Y + chroma index non-negative without per-pixel bounds checks.
const rlColorOffset = 512

// Component is the sampling geometry of one component.
type Component struct {
	HSampFactor   int
	VSampFactor   int
	DCHScaledSize int
	DCVScaledSize int
	// DownsampledWidth and DownsampledHeight are the dimensions of the real
	// (unpadded) samples of the plane. Filters must not read the padding the
	// block structure adds beyond them.
	DownsampledWidth  int
	DownsampledHeight int
}

// Config describes the conversion a Renderer performs.
type Config struct {
	JPEGColorSpace   domain.ColorSpace
	OutColorSpace    domain.ColorSpace
	ColorTransform   domain.ColorTransform
	NumComponents    int
	OutputComponents int
	OutputWidth      int

	MaxHSampFactor    int
	MaxVSampFactor    int
	MinDCTHScaledSize int
	MinDCTVScaledSize int
	CompInfo          []Component

	// FancyUpsampling enables the triangle filter for 2x chroma upsampling.
	FancyUpsampling bool
	// DisableChromaIDCTScaling records that chroma was decoded without the
	// scaled IDCT (libjpeg-turbo style pipeline).
	DisableChromaIDCTScaling bool
	// SawAdobeMarker records that the input JPEG carried an Adobe APP14 marker,
	// meaning 4-component CMYK/YCCK samples use inverted polarity (255 = no ink).
	SawAdobeMarker bool
}

// Renderer produces output rows from component planes. It reuses scratch
// buffers between rows and is not safe for concurrent use.
type Renderer struct {
	cfg     Config
	compBuf [4]Component
	tables  *colorconv.Tables
	clamp   []byte
	hasYCC  bool

	planes       [][][]byte // [component][row][column]
	planeHeights []int      // non-nil when planes are ring-buffered (logical heights)
	rowGroup     int

	vCbRow, vCrRow, vRRow, vKRow []int
	vScratch                     []int

	convert        convertFunc // row conversion chosen once by selectConverter
	hRatio, vRatio int         // chroma replication factors (1 without subsampling)
}

// New returns a Renderer for cfg using the given color conversion tables.
func New(cfg Config, tables *colorconv.Tables) *Renderer {
	rd := &Renderer{cfg: cfg, tables: tables, clamp: sharedClamp[:], hRatio: 1, vRatio: 1}
	if n := len(cfg.CompInfo); n > 0 {
		if n <= len(rd.compBuf) {
			copy(rd.compBuf[:n], cfg.CompInfo)
			rd.cfg.CompInfo = rd.compBuf[:n]
		} else {
			cloned := make([]Component, n)
			copy(cloned, cfg.CompInfo)
			rd.cfg.CompInfo = cloned
		}
	}
	rd.hasYCC = rd.hasYCCTables()
	if cfg.NumComponents >= 3 && len(rd.cfg.CompInfo) >= 2 {
		rd.hRatio = chromaRatio(&rd.cfg, 0)
		rd.vRatio = chromaRatio(&rd.cfg, 1)
	}
	rd.convert = selectConverter(&rd.cfg)
	return rd
}

// Row renders output row number rowGroup of the image from planes
// ([component][row][column]) into outputRow.
func (rd *Renderer) Row(planes [][][]byte, rowGroup int, outputRow []byte) {
	if rd == nil || rd.convert == nil {
		return
	}
	rd.planes = planes
	rd.planeHeights = nil
	rd.rowGroup = rowGroup
	rd.convert(rd, outputRow)
}

// RowWindow renders output row number rowGroup from ring-buffered component
// planes. For each component p, planes[p] holds a circular buffer of rows and
// planeHeights[p] gives the full logical plane height so edge clamping matches
// full-plane rendering identically.
func (rd *Renderer) RowWindow(planes [][][]byte, planeHeights []int, rowGroup int, outputRow []byte) {
	if rd == nil || rd.convert == nil {
		return
	}
	rd.planes = planes
	rd.planeHeights = planeHeights
	rd.rowGroup = rowGroup
	rd.convert(rd, outputRow)
}

// ScratchBytes returns the upper bound on heap bytes the renderer may lazily
// allocate for intermediate []int row scratch buffers.
func (rd *Renderer) ScratchBytes() int64 {
	if rd == nil || rd.cfg.OutputWidth <= 0 {
		return 0
	}
	w := int64(rd.cfg.OutputWidth)
	// Use 64-bit int width (8 bytes) for deterministic, conservative accounting
	// across architectures (matching decoder's 24-byte slice-header accounting).
	const intBytes = 8
	cfg := &rd.cfg
	rgbPassthrough := (cfg.JPEGColorSpace == domain.CSRGB && cfg.OutColorSpace == domain.CSRGB ||
		cfg.JPEGColorSpace == domain.CSBGRGB && cfg.OutColorSpace == domain.CSBGRGB) && cfg.NumComponents >= 3
	yccPassthrough := (cfg.JPEGColorSpace == domain.CSYCbCr && cfg.OutColorSpace == domain.CSYCbCr ||
		cfg.JPEGColorSpace == domain.CSBGYCC && cfg.OutColorSpace == domain.CSBGYCC) && cfg.NumComponents >= 3

	var ints int64
	switch {
	case cfg.NumComponents == 4:
		ints = 4 * w
		if cfg.FancyUpsampling {
			ints += w + 2
		}
	case cfg.OutputComponents == 1 && (cfg.JPEGColorSpace == domain.CSRGB || cfg.JPEGColorSpace == domain.CSBGRGB) && cfg.NumComponents >= 3:
		ints = 3 * w
		if cfg.FancyUpsampling {
			ints += w + 2
		}
	case cfg.OutputComponents == 1:
		if !comp0FullScale(cfg) {
			ints = w
			if cfg.FancyUpsampling {
				ints += w + 2
			}
		}
	case rgbPassthrough || yccPassthrough:
		ints = 3 * w
		if cfg.FancyUpsampling {
			ints += w + 2
		}
	case cfg.NumComponents == 1 && cfg.OutputComponents == 3:
		ints = 0
	case cfg.NumComponents >= 3 && yccSymmetricFastPath(cfg):
		// Fused H2V2/H2V1/H1V2 fancy YCbCr->RGB and replication use no row scratch.
		ints = 0
	case cfg.NumComponents >= 3:
		ints = 3 * w
		if cfg.FancyUpsampling {
			ints += w + 2
		}
	}
	return ints * intBytes
}

func (rd *Renderer) hasYCCTables() bool {
	return rd.tables != nil &&
		len(rd.tables.CrR) >= 256 && len(rd.tables.CbB) >= 256 &&
		len(rd.tables.CbG) >= 256 && len(rd.tables.CrG) >= 256
}

func (rd *Renderer) hasRGBYTables() bool {
	return rd.tables != nil &&
		len(rd.tables.RY) >= 256 && len(rd.tables.GY) >= 256 && len(rd.tables.BY) >= 256
}

var sharedClamp = func() [2048]byte {
	var t [2048]byte
	for i := range t {
		v := i - rlColorOffset
		switch {
		case v < 0:
			t[i] = 0
		case v > 255:
			t[i] = 255
		default:
			t[i] = byte(v)
		}
	}
	return t
}()

// clampTable returns the shared table mapping out-of-range intermediate sample
// values (offset by rlColorOffset) to 0..255.
func clampTable() []byte { return sharedClamp[:] }

// convertFunc renders the current row group into one output row.
type convertFunc func(rd *Renderer, out []byte)

// selectConverter picks the row conversion once, from the configuration alone,
// so rendering a row involves no per-row branching on color spaces or sampling.
func selectConverter(cfg *Config) convertFunc {
	rgbPassthrough := (cfg.JPEGColorSpace == domain.CSRGB && cfg.OutColorSpace == domain.CSRGB ||
		cfg.JPEGColorSpace == domain.CSBGRGB && cfg.OutColorSpace == domain.CSBGRGB) && cfg.NumComponents >= 3
	yccPassthrough := (cfg.JPEGColorSpace == domain.CSYCbCr && cfg.OutColorSpace == domain.CSYCbCr ||
		cfg.JPEGColorSpace == domain.CSBGYCC && cfg.OutColorSpace == domain.CSBGYCC) && cfg.NumComponents >= 3

	switch {
	case cfg.NumComponents == 4:
		return (*Renderer).upsampleAndConvert4
	case cfg.OutputComponents == 1 && (cfg.JPEGColorSpace == domain.CSRGB || cfg.JPEGColorSpace == domain.CSBGRGB) && cfg.NumComponents >= 3:
		return (*Renderer).convertRGBToGray
	case cfg.OutputComponents == 1:
		if comp0FullScale(cfg) {
			return (*Renderer).copyLuma
		}
		return (*Renderer).upsampleLuma
	case rgbPassthrough:
		return (*Renderer).upsampleRGB
	case yccPassthrough:
		return (*Renderer).upsampleThreeComponents
	case cfg.NumComponents == 1 && cfg.OutputComponents == 3:
		return (*Renderer).grayToRGB
	case cfg.NumComponents >= 3 && yccSymmetricFastPath(cfg):
		if cfg.FancyUpsampling {
			switch fancyChroma(cfg) {
			case fancyH2V2:
				return (*Renderer).yccFancyH2V2ToRGB
			case fancyH2V1:
				return (*Renderer).yccFancyH2V1ToRGB
			case fancyH1V2:
				return (*Renderer).yccFancyH1V2ToRGB
			}
		}
		return (*Renderer).yccReplicateToRGB
	case cfg.NumComponents >= 3:
		return (*Renderer).yccGeneralToRGB
	default:
		return (*Renderer).copyLuma
	}
}

func comp0FullScale(cfg *Config) bool {
	if len(cfg.CompInfo) == 0 {
		return true
	}
	fullH := cfg.MaxHSampFactor * cfg.MinDCTHScaledSize
	fullV := cfg.MaxVSampFactor * cfg.MinDCTVScaledSize
	if fullH <= 0 || fullV <= 0 {
		return true
	}
	c0 := &cfg.CompInfo[0]
	return c0.HSampFactor*c0.DCHScaledSize == fullH && c0.VSampFactor*c0.DCVScaledSize == fullV
}

// yccSymmetricFastPath reports whether components 0, 1, 2 match the symmetric
// unsubsampled-Y / equal-integral-chroma layout assumed by the fast YCC rows.
func yccSymmetricFastPath(cfg *Config) bool {
	if cfg.NumComponents < 3 || len(cfg.CompInfo) < 3 {
		return false
	}
	fullH := cfg.MaxHSampFactor * cfg.MinDCTHScaledSize
	fullV := cfg.MaxVSampFactor * cfg.MinDCTVScaledSize
	if fullH <= 0 || fullV <= 0 {
		return false
	}
	c0, c1, c2 := &cfg.CompInfo[0], &cfg.CompInfo[1], &cfg.CompInfo[2]
	c0H, c0V := c0.HSampFactor*c0.DCHScaledSize, c0.VSampFactor*c0.DCVScaledSize
	c1H, c1V := c1.HSampFactor*c1.DCHScaledSize, c1.VSampFactor*c1.DCVScaledSize
	c2H, c2V := c2.HSampFactor*c2.DCHScaledSize, c2.VSampFactor*c2.DCVScaledSize
	if c0H != fullH || c0V != fullV {
		return false
	}
	if c1H <= 0 || c1V <= 0 || c1H != c2H || c1V != c2V {
		return false
	}
	if c1.DownsampledWidth != c2.DownsampledWidth || c1.DownsampledHeight != c2.DownsampledHeight {
		return false
	}
	return fullH%c1H == 0 && fullV%c1V == 0
}

// fancyKind identifies the libjpeg triangle-filter upsamplers.
type fancyKind int

const (
	fancyNone fancyKind = iota
	fancyH2V2
	fancyH2V1
	fancyH1V2
)

// fancyChroma reports which triangle filter libjpeg(-turbo) applies to the
// chroma planes, if any. The horizontal filters need more than two real
// chroma columns, as in jdsample.c.
func fancyChroma(cfg *Config) fancyKind {
	h, v := chromaRatio(cfg, 0), chromaRatio(cfg, 1)
	wide := cfg.CompInfo[1].DownsampledWidth > 2
	switch {
	case h == 2 && v == 2 && wide:
		return fancyH2V2
	case h == 2 && v == 1 && wide:
		return fancyH2V1
	case h == 1 && v == 2 && cfg.CompInfo[1].DownsampledWidth > 0:
		return fancyH1V2
	}
	return fancyNone
}

// chromaRatio returns the integral replication factor of the chroma planes
// against luma: axis 0 horizontal, 1 vertical (1 when not subsampled).
func chromaRatio(cfg *Config, axis int) int {
	y, cb := &cfg.CompInfo[0], &cfg.CompInfo[1]
	if axis == 0 {
		return ratioOrOne(y.HSampFactor*y.DCHScaledSize, cb.HSampFactor*cb.DCHScaledSize)
	}
	return ratioOrOne(y.VSampFactor*y.DCVScaledSize, cb.VSampFactor*cb.DCVScaledSize)
}

// planeRow returns row r of component plane p, clamped to the logical plane
// height and mapped modulo len(plane) when ring-buffered.
func (rd *Renderer) planeRow(p, r int) []byte {
	if p < 0 || p >= len(rd.planes) {
		return nil
	}
	plane := rd.planes[p]
	n := len(plane)
	if n == 0 {
		return nil
	}
	if r < 0 {
		r = 0
	}
	if len(rd.planeHeights) > p {
		logical := rd.planeHeights[p]
		if logical <= 0 {
			return nil
		}
		if r >= logical {
			r = logical - 1
		}
		if n&(n-1) == 0 {
			return plane[r&(n-1)]
		}
		return plane[r%n]
	}
	if r >= n {
		r = n - 1
	}
	return plane[r]
}

// copyLuma outputs the luma plane unchanged (grayscale output).
func (rd *Renderer) copyLuma(out []byte) {
	n := rd.cfg.OutputWidth
	if n <= 0 || len(rd.planes) == 0 {
		return
	}
	src := rd.planeRow(0, rd.rowGroup)
	if n > len(src) {
		n = len(src)
	}
	if n > len(out) {
		n = len(out)
	}
	copy(out[:n], src[:n])
}

// upsampleLuma outputs a subsampled component 0 upsampled to OutputWidth.
func (rd *Renderer) upsampleLuma(out []byte) {
	width := rd.cfg.OutputWidth
	if width <= 0 || len(rd.planes) == 0 {
		return
	}
	if width > len(out) {
		width = len(out)
	}
	if cap(rd.vRRow) < width {
		rd.vRRow = make([]int, width)
	}
	luma := rd.vRRow[:width]
	rd.upsampleComponentToInt(0, rd.rowGroup, luma)
	for col := 0; col < width; col++ {
		out[col] = byte(luma[col])
	}
}

// grayToRGB replicates the single component into R, G and B.
func (rd *Renderer) grayToRGB(out []byte) {
	width := rd.cfg.OutputWidth
	if width <= 0 || len(rd.planes) == 0 {
		return
	}
	y := rd.planeRow(0, rd.rowGroup)
	if len(y) == 0 {
		return
	}
	if maxW := len(out) / 3; width > maxW {
		width = maxW
	}
	for col := 0; col < width; col++ {
		c := col
		if c >= len(y) {
			c = len(y) - 1
		}
		v := y[c]
		out[col*3], out[col*3+1], out[col*3+2] = v, v, v
	}
}

// yccGeneralToRGB converts 3-component YCbCr/BG-YCC with arbitrary per-component
// sampling (asymmetric Cb/Cr, subsampled Y, or rational ratios like 3:2) to RGB.
func (rd *Renderer) yccGeneralToRGB(out []byte) {
	width := rd.cfg.OutputWidth
	if width <= 0 || len(rd.planes) < 3 || len(out)/3 < width {
		return
	}
	if cap(rd.vRRow) < width {
		rd.vRRow = make([]int, width)
	}
	if cap(rd.vCbRow) < width {
		rd.vCbRow = make([]int, width)
	}
	if cap(rd.vCrRow) < width {
		rd.vCrRow = make([]int, width)
	}
	yRow := rd.vRRow[:width]
	cbRow := rd.vCbRow[:width]
	crRow := rd.vCrRow[:width]
	rd.upsampleComponentToInt(0, rd.rowGroup, yRow)
	rd.upsampleComponentToInt(1, rd.rowGroup, cbRow)
	rd.upsampleComponentToInt(2, rd.rowGroup, crRow)
	if !rd.hasYCCTables() {
		for col := 0; col < width; col++ {
			r, g, b := ycbcrToRGB(clampSample(yRow[col]), clampSample(cbRow[col]), clampSample(crRow[col]))
			idx := col * 3
			out[idx], out[idx+1], out[idx+2] = byte(r), byte(g), byte(b)
		}
		return
	}
	for col := 0; col < width; col++ {
		rd.putRGB(out, col, yRow[col], cbRow[col], crRow[col])
	}
}

// putRGB converts one YCbCr sample to RGB through the lookup tables and
// stores it at pixel col of out.
func (rd *Renderer) putRGB(out []byte, col, y, cb, cr int) {
	idx := col * 3
	if !rd.hasYCCTables() {
		r, g, b := ycbcrToRGB(clampSample(y), clampSample(cb), clampSample(cr))
		out[idx], out[idx+1], out[idx+2] = byte(r), byte(g), byte(b)
		return
	}
	t := rd.tables
	r := y + t.CrR[cr]
	g := y + rd.greenContribution(cb, cr, t.CbG, t.CrG)
	b := y + t.CbB[cb]
	out[idx] = rd.clamp[r+rlColorOffset]
	out[idx+1] = rd.clamp[g+rlColorOffset]
	out[idx+2] = rd.clamp[b+rlColorOffset]
}

// yccReplicateToRGB converts YCbCr to RGB, replicating each chroma sample over
// its hRatio x vRatio luma samples (all of 4:4:4, 4:2:2, 4:4:0, 4:2:0, 4:1:1
// without the fancy filter).
func (rd *Renderer) yccReplicateToRGB(out []byte) {
	yRow, yData := rd.lumaRow()
	hRatio, vRatio := rd.hRatio, rd.vRatio
	if vRatio <= 0 {
		vRatio = 1
	}
	cbRow := rd.chromaRow(1, yRow/vRatio)
	crRow := rd.chromaRow(2, yRow/vRatio)
	rd.replicateRow(out, yData, cbRow, crRow, hRatio)
}

// replicateRow is the inner loop of yccReplicateToRGB. The chroma terms of the
// conversion do not depend on luma, so they are looked up once per chroma
// sample and reused for the hRatio luma samples it covers; the result is
// identical to calling putRGB for every pixel.
func (rd *Renderer) replicateRow(out, yData, cbRow, crRow []byte, hRatio int) {
	width := rd.cfg.OutputWidth
	if width <= 0 || hRatio <= 0 || len(yData) < width || len(cbRow) == 0 || len(crRow) == 0 || len(out)/3 < width {
		return
	}
	last := len(cbRow) - 1
	if len(crRow)-1 < last {
		last = len(crRow) - 1
	}
	if len(rd.cfg.CompInfo) >= 2 {
		if dw := rd.cfg.CompInfo[1].DownsampledWidth; dw > 0 && dw-1 < last {
			last = dw - 1
		}
	}
	if !rd.hasYCC {
		px := 0
		oi := 0
		for c := 0; px < width; c++ {
			cc := c
			if cc > last {
				cc = last
			}
			cb, cr := int(cbRow[cc]), int(crRow[cc])
			end := px + hRatio
			if end > width {
				end = width
			}
			for ; px < end; px++ {
				r, g, b := ycbcrToRGB(int(yData[px]), cb, cr)
				out[oi], out[oi+1], out[oi+2] = byte(r), byte(g), byte(b)
				oi += 3
			}
		}
		return
	}
	t := rd.tables
	yData = yData[:width]
	out = out[:width*3]

	// Fast compact-array path (all colorconv.NewTables* instances).
	if t.HasYCC {
		crR, cbB, cbG, crG := &t.CrRArr, &t.CbBArr, &t.CbGArr, &t.CrGArr

		// Specialized 1:1 path (4:4:4 and IJG 9f scaled-IDCT 4:2:0) with zero per-pixel BCE.
		if hRatio == 1 && last >= width-1 {
			cb := cbRow[:width]
			cr := crRow[:width]
			o := out
			for px := 0; px < len(yData) && len(o) >= 3; px++ {
				y := int(yData[px]) + rlColorOffset
				cbv := cb[px]
				crv := cr[px]
				o[0] = sharedClamp[uint(y+int(crR[crv]))&2047]
				o[1] = sharedClamp[uint(y+int((cbG[cbv]+crG[crv])>>16))&2047]
				o[2] = sharedClamp[uint(y+int(cbB[cbv]))&2047]
				o = o[3:]
			}
			return
		}

		// Specialized 2:1 path (4:2:0 / 4:2:2 nearest-neighbor upsampling) with zero per-pixel BCE.
		if hRatio == 2 {
			pairs := width >> 1
			if pairs > 0 && last >= pairs-1 {
				cb := cbRow[:pairs]
				cr := crRow[:pairs]
				y := yData[:pairs*2]
				o := out[:pairs*6]
				for c := 0; c < len(cb) && len(y) >= 2 && len(o) >= 6; c++ {
					cbv := cb[c]
					crv := cr[c]
					rOff := int(crR[crv]) + rlColorOffset
					gOff := int((cbG[cbv]+crG[crv])>>16) + rlColorOffset
					bOff := int(cbB[cbv]) + rlColorOffset
					y0 := int(y[0])
					y1 := int(y[1])
					o[0] = sharedClamp[uint(y0+rOff)&2047]
					o[1] = sharedClamp[uint(y0+gOff)&2047]
					o[2] = sharedClamp[uint(y0+bOff)&2047]
					o[3] = sharedClamp[uint(y1+rOff)&2047]
					o[4] = sharedClamp[uint(y1+gOff)&2047]
					o[5] = sharedClamp[uint(y1+bOff)&2047]
					y = y[2:]
					o = o[6:]
				}
				if pairs*2 < width {
					cc := pairs
					if cc > last {
						cc = last
					}
					cbv := cbRow[cc]
					crv := crRow[cc]
					yv := int(yData[pairs*2]) + rlColorOffset
					oi := pairs * 6
					out[oi] = sharedClamp[uint(yv+int(crR[crv]))&2047]
					out[oi+1] = sharedClamp[uint(yv+int((cbG[cbv]+crG[crv])>>16))&2047]
					out[oi+2] = sharedClamp[uint(yv+int(cbB[cbv]))&2047]
				}
				return
			}
		}

		px := 0
		o := out
		for c := 0; px < width; c++ {
			cc := c
			if cc > last {
				cc = last
			}
			cbv, crv := cbRow[cc], crRow[cc]
			rOff := int(crR[crv]) + rlColorOffset
			gOff := int((cbG[cbv]+crG[crv])>>16) + rlColorOffset
			bOff := int(cbB[cbv]) + rlColorOffset
			end := px + hRatio
			if end > width {
				end = width
			}
			for ; px < end && len(o) >= 3; px++ {
				yv := int(yData[px])
				o[0] = sharedClamp[uint(yv+rOff)&2047]
				o[1] = sharedClamp[uint(yv+gOff)&2047]
				o[2] = sharedClamp[uint(yv+bOff)&2047]
				o = o[3:]
			}
		}
		return
	}

	crR, cbB, cbG, crG := t.CrR, t.CbB, t.CbG, t.CrG
	_, _, _, _ = crR[255], cbB[255], cbG[255], crG[255]
	px := 0
	o := out
	for c := 0; px < width; c++ {
		cc := c
		if cc > last {
			cc = last
		}
		cb, cr := cbRow[cc], crRow[cc]
		rOff := crR[cr] + rlColorOffset
		gOff := ((cbG[cb] + crG[cr]) >> 16) + rlColorOffset
		bOff := cbB[cb] + rlColorOffset
		end := px + hRatio
		if end > width {
			end = width
		}
		for ; px < end && len(o) >= 3; px++ {
			yv := int(yData[px])
			o[0] = sharedClamp[uint(yv+rOff)&2047]
			o[1] = sharedClamp[uint(yv+gOff)&2047]
			o[2] = sharedClamp[uint(yv+bOff)&2047]
			o = o[3:]
		}
	}
}

// chromaRow returns the real (unpadded) chroma row r of plane p, clamped to
// the rows that exist: libjpeg replicates the first and last real row for the
// context above the image and below it.
func (rd *Renderer) chromaRow(p int, r int) []byte {
	if p >= 0 && p < len(rd.cfg.CompInfo) {
		if last := rd.cfg.CompInfo[p].DownsampledHeight - 1; last >= 0 && r > last {
			r = last
		}
	}
	if r < 0 {
		r = 0
	}
	return rd.planeRow(p, r)
}

// scratchChroma returns the two reusable upsampled-chroma rows of length n.
func (rd *Renderer) scratchChroma(n int) (cb, cr []int) {
	if cap(rd.vCbRow) < n {
		rd.vCbRow = make([]int, n)
		rd.vCrRow = make([]int, n)
	}
	return rd.vCbRow[:n], rd.vCrRow[:n]
}

// emitUpsampled converts the luma row and the upsampled chroma rows to RGB.
func (rd *Renderer) emitUpsampled(out []byte, yData []byte, cbUp, crUp []int) {
	width := rd.cfg.OutputWidth
	if width <= 0 || len(yData) < width || len(cbUp) == 0 || len(crUp) == 0 || len(out)/3 < width {
		return
	}
	last := len(cbUp) - 1
	if len(crUp)-1 < last {
		last = len(crUp) - 1
	}
	if !rd.hasYCCTables() {
		oi := 0
		for col := 0; col < width; col++ {
			u := col
			if u > last {
				u = last
			}
			r, g, b := ycbcrToRGB(int(yData[col]), clampSample(cbUp[u]), clampSample(crUp[u]))
			out[oi], out[oi+1], out[oi+2] = byte(r), byte(g), byte(b)
			oi += 3
		}
		return
	}
	t := rd.tables
	crR, cbB, cbG, crG := t.CrR, t.CbB, t.CbG, t.CrG
	clamp := rd.clamp
	_, _, _, _ = crR[255], cbB[255], cbG[255], crG[255]
	yData = yData[:width]
	out = out[:width*3]
	if last >= width-1 {
		cbUp = cbUp[:width]
		crUp = crUp[:width]
		oi := 0
		for col := 0; col < width; col++ {
			cb, cr := cbUp[col], crUp[col]
			y := int(yData[col]) + rlColorOffset
			out[oi] = clamp[y+crR[cr]]
			out[oi+1] = clamp[y+((cbG[cb]+crG[cr])>>16)]
			out[oi+2] = clamp[y+cbB[cb]]
			oi += 3
		}
		return
	}
	oi := 0
	for col := 0; col < width; col++ {
		u := col
		if u > last {
			u = last
		}
		cb, cr := cbUp[u], crUp[u]
		y := int(yData[col]) + rlColorOffset
		out[oi] = clamp[y+crR[cr]]
		out[oi+1] = clamp[y+((cbG[cb]+crG[cr])>>16)]
		out[oi+2] = clamp[y+cbB[cb]]
		oi += 3
	}
}

func (rd *Renderer) lumaRow() (yRow int, yData []byte) {
	if len(rd.planes) == 0 || len(rd.planes[0]) == 0 {
		return 0, nil
	}
	yRow = rd.rowGroup
	if yRow < 0 {
		yRow = 0
	}
	if len(rd.planeHeights) > 0 {
		logical := rd.planeHeights[0]
		if logical <= 0 {
			return 0, nil
		}
		if yRow >= logical {
			yRow = logical - 1
		}
		plane := rd.planes[0]
		n := len(plane)
		if n&(n-1) == 0 {
			return yRow, plane[yRow&(n-1)]
		}
		return yRow, plane[yRow%n]
	}
	if yRow >= len(rd.planes[0]) {
		yRow = len(rd.planes[0]) - 1
	}
	return yRow, rd.planes[0][yRow]
}

// h2v2Row upsamples one chroma plane row pair of 2x2 subsampled data into dst
// (length 2*srcLen) with the triangle filter of h2v2_fancy_upsample:
// colsum = near*3 + far absorbs the vertical weighting and
// (thiscolsum*3 + neighbor_colsum + bias) >> 4 the horizontal one.
func h2v2Row(dst []int, near, far []byte, srcLen int) {
	this := int(near[0])*3 + int(far[0])
	next := this
	if srcLen > 1 {
		next = int(near[1])*3 + int(far[1])
	}
	dst[0] = (this*4 + 8) >> 4
	dst[1] = (this*3 + next + 7) >> 4
	last := this
	this = next
	for c := 1; c < srcLen-1; c++ {
		next = int(near[c+1])*3 + int(far[c+1])
		dst[2*c] = (this*3 + last + 8) >> 4
		dst[2*c+1] = (this*3 + next + 7) >> 4
		last = this
		this = next
	}
	if srcLen > 1 {
		dst[2*srcLen-2] = (this*3 + last + 8) >> 4
		dst[2*srcLen-1] = (this*4 + 7) >> 4
	}
}

// yccFancyH2V2ToRGB converts 2x2 subsampled YCbCr to RGB with the libjpeg h2v2
// "fancy" triangle filter in a single fused pass without intermediate []int
// scratch buffers or per-pixel bounds checks.
func (rd *Renderer) yccFancyH2V2ToRGB(out []byte) {
	width := rd.cfg.OutputWidth
	yRow, yData := rd.lumaRow()
	if width <= 0 || len(yData) < width || len(out)/3 < width || len(rd.cfg.CompInfo) < 3 {
		return
	}
	c := yRow >> 1
	far := c - 1
	if yRow&1 == 1 {
		far = c + 1
	}
	cbNear, cbFar := rd.chromaRow(1, c), rd.chromaRow(1, far)
	crNear, crFar := rd.chromaRow(2, c), rd.chromaRow(2, far)
	srcLen := min(rd.cfg.CompInfo[1].DownsampledWidth, len(cbNear), len(cbFar), len(crNear), len(crFar))
	if srcLen <= 0 {
		return
	}
	if rd.tables == nil || !rd.tables.HasYCC {
		cbUp, crUp := rd.scratchChroma(2 * srcLen)
		h2v2Row(cbUp, cbNear, cbFar, srcLen)
		h2v2Row(crUp, crNear, crFar, srcLen)
		rd.emitUpsampled(out, yData, cbUp, crUp)
		return
	}

	t := rd.tables
	crR, cbB, cbG, crG := &t.CrRArr, &t.CbBArr, &t.CbGArr, &t.CrGArr
	yData = yData[:width]
	out = out[:width*3]

	cbThis := int(cbNear[0])*3 + int(cbFar[0])
	crThis := int(crNear[0])*3 + int(crFar[0])
	cbNext, crNext := cbThis, crThis
	if srcLen > 1 {
		cbNext = int(cbNear[1])*3 + int(cbFar[1])
		crNext = int(crNear[1])*3 + int(crFar[1])
	}

	// Column 0 (left boundary: (this*4 + 8) >> 4).
	cb0 := byte((cbThis*4 + 8) >> 4)
	cr0 := byte((crThis*4 + 8) >> 4)
	y0 := int(yData[0]) + rlColorOffset
	out[0] = sharedClamp[uint(y0+int(crR[cr0]))&2047]
	out[1] = sharedClamp[uint(y0+int((cbG[cb0]+crG[cr0])>>16))&2047]
	out[2] = sharedClamp[uint(y0+int(cbB[cb0]))&2047]
	if width == 1 {
		return
	}

	// Column 1 ((this*3 + next + 7) >> 4).
	cb1 := byte((cbThis*3 + cbNext + 7) >> 4)
	cr1 := byte((crThis*3 + crNext + 7) >> 4)
	y1 := int(yData[1]) + rlColorOffset
	out[3] = sharedClamp[uint(y1+int(crR[cr1]))&2047]
	out[4] = sharedClamp[uint(y1+int((cbG[cb1]+crG[cr1])>>16))&2047]
	out[5] = sharedClamp[uint(y1+int(cbB[cb1]))&2047]
	if width == 2 {
		return
	}

	if srcLen == 1 {
		rOff := int(crR[cr1]) + rlColorOffset
		gOff := int((cbG[cb1]+crG[cr1])>>16) + rlColorOffset
		bOff := int(cbB[cb1]) + rlColorOffset
		o := out[6:]
		for col := 2; col < len(yData) && len(o) >= 3; col++ {
			yv := int(yData[col])
			o[0] = sharedClamp[uint(yv+rOff)&2047]
			o[1] = sharedClamp[uint(yv+gOff)&2047]
			o[2] = sharedClamp[uint(yv+bOff)&2047]
			o = o[3:]
		}
		return
	}

	cbLast, cbThis := cbThis, cbNext
	crLast, crThis := crThis, crNext

	interiorEnd := srcLen - 1
	if halfW := width >> 1; halfW < interiorEnd {
		interiorEnd = halfW
	}
	if interiorEnd > 1 {
		cbN := cbNear[2 : interiorEnd+1]
		cbF := cbFar[2 : interiorEnd+1]
		crN := crNear[2 : interiorEnd+1]
		crF := crFar[2 : interiorEnd+1]
		_ = cbF[len(cbN)-1]
		_ = crN[len(cbN)-1]
		_ = crF[len(cbN)-1]
		y := yData[2 : interiorEnd*2]
		o := out[6 : interiorEnd*6]
		for i := 0; i < len(cbN) && len(y) >= 2 && len(o) >= 6; i++ {
			cbNext = int(cbN[i])*3 + int(cbF[i])
			crNext = int(crN[i])*3 + int(crF[i])
			c0b := byte((cbThis*3 + cbLast + 8) >> 4)
			c0r := byte((crThis*3 + crLast + 8) >> 4)
			c1b := byte((cbThis*3 + cbNext + 7) >> 4)
			c1r := byte((crThis*3 + crNext + 7) >> 4)
			cbLast, cbThis = cbThis, cbNext
			crLast, crThis = crThis, crNext

			ya := int(y[0]) + rlColorOffset
			o[0] = sharedClamp[uint(ya+int(crR[c0r]))&2047]
			o[1] = sharedClamp[uint(ya+int((cbG[c0b]+crG[c0r])>>16))&2047]
			o[2] = sharedClamp[uint(ya+int(cbB[c0b]))&2047]

			yb := int(y[1]) + rlColorOffset
			o[3] = sharedClamp[uint(yb+int(crR[c1r]))&2047]
			o[4] = sharedClamp[uint(yb+int((cbG[c1b]+crG[c1r])>>16))&2047]
			o[5] = sharedClamp[uint(yb+int(cbB[c1b]))&2047]

			y = y[2:]
			o = o[6:]
		}
	}

	col := interiorEnd * 2
	if col < 2 {
		col = 2
	}
	if col >= width {
		return
	}

	// Emit the even pixel of chroma column interiorEnd (either odd-width interior
	// pixel or the 2*(srcLen-1) right-boundary pixel). Both use (this*3+last+8)>>4.
	cEvenB := byte((cbThis*3 + cbLast + 8) >> 4)
	cEvenR := byte((crThis*3 + crLast + 8) >> 4)
	ye := int(yData[col]) + rlColorOffset
	oi := col * 3
	out[oi] = sharedClamp[uint(ye+int(crR[cEvenR]))&2047]
	out[oi+1] = sharedClamp[uint(ye+int((cbG[cEvenB]+crG[cEvenR])>>16))&2047]
	out[oi+2] = sharedClamp[uint(ye+int(cbB[cEvenB]))&2047]
	col++
	if col >= width {
		return
	}

	// Rightmost pixel (2*srcLen - 1) and any trailing pixels if chroma is short.
	cOddB := byte((cbThis*4 + 7) >> 4)
	cOddR := byte((crThis*4 + 7) >> 4)
	rOff := int(crR[cOddR]) + rlColorOffset
	gOff := int((cbG[cOddB]+crG[cOddR])>>16) + rlColorOffset
	bOff := int(cbB[cOddB]) + rlColorOffset
	o := out[col*3:]
	for ; col < len(yData) && len(o) >= 3; col++ {
		yv := int(yData[col])
		o[0] = sharedClamp[uint(yv+rOff)&2047]
		o[1] = sharedClamp[uint(yv+gOff)&2047]
		o[2] = sharedClamp[uint(yv+bOff)&2047]
		o = o[3:]
	}
}

// h2v1Row doubles one chroma row with the triangle filter of
// h2v1_fancy_upsample.
func h2v1Row(dst []int, src []byte, srcLen int) {
	v := int(src[0])
	dst[0] = v
	if srcLen > 1 {
		dst[1] = (v*3 + int(src[1]) + 2) >> 2
	} else {
		dst[1] = v
	}
	for c := 1; c < srcLen-1; c++ {
		v3 := int(src[c]) * 3
		dst[2*c] = (v3 + int(src[c-1]) + 1) >> 2
		dst[2*c+1] = (v3 + int(src[c+1]) + 2) >> 2
	}
	if srcLen > 1 {
		last := int(src[srcLen-1])
		dst[2*srcLen-2] = (last*3 + int(src[srcLen-2]) + 1) >> 2
		dst[2*srcLen-1] = last
	}
}

// yccFancyH2V1ToRGB converts horizontally 2x subsampled YCbCr (4:2:2) with the
// libjpeg h2v1 fancy filter in a single fused pass.
func (rd *Renderer) yccFancyH2V1ToRGB(out []byte) {
	width := rd.cfg.OutputWidth
	yRow, yData := rd.lumaRow()
	if width <= 0 || len(yData) < width || len(out)/3 < width || len(rd.cfg.CompInfo) < 3 {
		return
	}
	cbRow, crRow := rd.chromaRow(1, yRow), rd.chromaRow(2, yRow)
	srcLen := min(rd.cfg.CompInfo[1].DownsampledWidth, len(cbRow), len(crRow))
	if srcLen <= 0 {
		return
	}
	if rd.tables == nil || !rd.tables.HasYCC {
		cbUp, crUp := rd.scratchChroma(2 * srcLen)
		h2v1Row(cbUp, cbRow, srcLen)
		h2v1Row(crUp, crRow, srcLen)
		rd.emitUpsampled(out, yData, cbUp, crUp)
		return
	}

	t := rd.tables
	crR, cbB, cbG, crG := &t.CrRArr, &t.CbBArr, &t.CbGArr, &t.CrGArr
	yData = yData[:width]
	out = out[:width*3]

	cb0, cr0 := cbRow[0], crRow[0]
	y0 := int(yData[0]) + rlColorOffset
	out[0] = sharedClamp[uint(y0+int(crR[cr0]))&2047]
	out[1] = sharedClamp[uint(y0+int((cbG[cb0]+crG[cr0])>>16))&2047]
	out[2] = sharedClamp[uint(y0+int(cbB[cb0]))&2047]
	if width == 1 {
		return
	}

	cb1, cr1 := cb0, cr0
	if srcLen > 1 {
		cb1 = byte((int(cb0)*3 + int(cbRow[1]) + 2) >> 2)
		cr1 = byte((int(cr0)*3 + int(crRow[1]) + 2) >> 2)
	}
	y1 := int(yData[1]) + rlColorOffset
	out[3] = sharedClamp[uint(y1+int(crR[cr1]))&2047]
	out[4] = sharedClamp[uint(y1+int((cbG[cb1]+crG[cr1])>>16))&2047]
	out[5] = sharedClamp[uint(y1+int(cbB[cb1]))&2047]
	if width == 2 {
		return
	}

	if srcLen == 1 {
		rOff := int(crR[cr1]) + rlColorOffset
		gOff := int((cbG[cb1]+crG[cr1])>>16) + rlColorOffset
		bOff := int(cbB[cb1]) + rlColorOffset
		o := out[6:]
		for col := 2; col < len(yData) && len(o) >= 3; col++ {
			yv := int(yData[col])
			o[0] = sharedClamp[uint(yv+rOff)&2047]
			o[1] = sharedClamp[uint(yv+gOff)&2047]
			o[2] = sharedClamp[uint(yv+bOff)&2047]
			o = o[3:]
		}
		return
	}

	interiorEnd := srcLen - 1
	if halfW := width >> 1; halfW < interiorEnd {
		interiorEnd = halfW
	}
	if interiorEnd > 1 {
		cbSlice := cbRow[:interiorEnd+1]
		crSlice := crRow[:interiorEnd+1]
		y := yData[2 : interiorEnd*2]
		o := out[6 : interiorEnd*6]
		for c := 1; c < interiorEnd && len(y) >= 2 && len(o) >= 6; c++ {
			cb3 := int(cbSlice[c]) * 3
			cr3 := int(crSlice[c]) * 3
			c0b := byte((cb3 + int(cbSlice[c-1]) + 1) >> 2)
			c0r := byte((cr3 + int(crSlice[c-1]) + 1) >> 2)
			c1b := byte((cb3 + int(cbSlice[c+1]) + 2) >> 2)
			c1r := byte((cr3 + int(crSlice[c+1]) + 2) >> 2)

			ya := int(y[0]) + rlColorOffset
			o[0] = sharedClamp[uint(ya+int(crR[c0r]))&2047]
			o[1] = sharedClamp[uint(ya+int((cbG[c0b]+crG[c0r])>>16))&2047]
			o[2] = sharedClamp[uint(ya+int(cbB[c0b]))&2047]

			yb := int(y[1]) + rlColorOffset
			o[3] = sharedClamp[uint(yb+int(crR[c1r]))&2047]
			o[4] = sharedClamp[uint(yb+int((cbG[c1b]+crG[c1r])>>16))&2047]
			o[5] = sharedClamp[uint(yb+int(cbB[c1b]))&2047]

			y = y[2:]
			o = o[6:]
		}
	}

	col := interiorEnd * 2
	if col < 2 {
		col = 2
	}
	if col >= width {
		return
	}
	cEvenB := byte((int(cbRow[interiorEnd])*3 + int(cbRow[interiorEnd-1]) + 1) >> 2)
	cEvenR := byte((int(crRow[interiorEnd])*3 + int(crRow[interiorEnd-1]) + 1) >> 2)
	ye := int(yData[col]) + rlColorOffset
	oi := col * 3
	out[oi] = sharedClamp[uint(ye+int(crR[cEvenR]))&2047]
	out[oi+1] = sharedClamp[uint(ye+int((cbG[cEvenB]+crG[cEvenR])>>16))&2047]
	out[oi+2] = sharedClamp[uint(ye+int(cbB[cEvenB]))&2047]
	col++
	if col >= width {
		return
	}
	cOddB, cOddR := cbRow[srcLen-1], crRow[srcLen-1]
	rOff := int(crR[cOddR]) + rlColorOffset
	gOff := int((cbG[cOddB]+crG[cOddR])>>16) + rlColorOffset
	bOff := int(cbB[cOddB]) + rlColorOffset
	o := out[col*3:]
	for ; col < len(yData) && len(o) >= 3; col++ {
		yv := int(yData[col])
		o[0] = sharedClamp[uint(yv+rOff)&2047]
		o[1] = sharedClamp[uint(yv+gOff)&2047]
		o[2] = sharedClamp[uint(yv+bOff)&2047]
		o = o[3:]
	}
}

// h1v2Row applies the vertical triangle filter of h1v2_fancy_upsample:
// (near*3 + far + bias) >> 2 with bias 1 for the upper and 2 for the lower
// output row.
func h1v2Row(dst []int, near, far []byte, n, bias int) {
	for c := 0; c < n; c++ {
		dst[c] = (int(near[c])*3 + int(far[c]) + bias) >> 2
	}
}

// yccFancyH1V2ToRGB converts vertically 2x subsampled YCbCr (4:4:0) with the
// libjpeg-turbo h1v2 fancy filter in a single fused pass.
func (rd *Renderer) yccFancyH1V2ToRGB(out []byte) {
	width := rd.cfg.OutputWidth
	yRow, yData := rd.lumaRow()
	if width <= 0 || len(yData) < width || len(out)/3 < width || len(rd.cfg.CompInfo) < 3 {
		return
	}
	c := yRow >> 1
	far, bias := c-1, 1
	if yRow&1 == 1 {
		far, bias = c+1, 2
	}
	cbNear, cbFar := rd.chromaRow(1, c), rd.chromaRow(1, far)
	crNear, crFar := rd.chromaRow(2, c), rd.chromaRow(2, far)
	n := min(rd.cfg.CompInfo[1].DownsampledWidth, len(cbNear), len(cbFar), len(crNear), len(crFar))
	if n <= 0 {
		return
	}
	if rd.tables == nil || !rd.tables.HasYCC {
		cbUp, crUp := rd.scratchChroma(n)
		h1v2Row(cbUp, cbNear, cbFar, n, bias)
		h1v2Row(crUp, crNear, crFar, n, bias)
		rd.emitUpsampled(out, yData, cbUp, crUp)
		return
	}

	t := rd.tables
	crR, cbB, cbG, crG := &t.CrRArr, &t.CbBArr, &t.CbGArr, &t.CrGArr
	yData = yData[:width]
	out = out[:width*3]
	limit := n
	if width < limit {
		limit = width
	}
	cbN, cbF := cbNear[:limit], cbFar[:limit]
	crN, crF := crNear[:limit], crFar[:limit]
	_ = cbF[limit-1]
	_ = crN[limit-1]
	_ = crF[limit-1]
	o := out
	for col := 0; col < limit && len(o) >= 3; col++ {
		cbv := byte((int(cbN[col])*3 + int(cbF[col]) + bias) >> 2)
		crv := byte((int(crN[col])*3 + int(crF[col]) + bias) >> 2)
		yv := int(yData[col]) + rlColorOffset
		o[0] = sharedClamp[uint(yv+int(crR[crv]))&2047]
		o[1] = sharedClamp[uint(yv+int((cbG[cbv]+crG[crv])>>16))&2047]
		o[2] = sharedClamp[uint(yv+int(cbB[cbv]))&2047]
		o = o[3:]
	}
	if limit < width {
		cbLast := byte((int(cbNear[n-1])*3 + int(cbFar[n-1]) + bias) >> 2)
		crLast := byte((int(crNear[n-1])*3 + int(crFar[n-1]) + bias) >> 2)
		rOff := int(crR[crLast]) + rlColorOffset
		gOff := int((cbG[cbLast]+crG[crLast])>>16) + rlColorOffset
		bOff := int(cbB[cbLast]) + rlColorOffset
		for col := limit; col < len(yData) && len(o) >= 3; col++ {
			yv := int(yData[col])
			o[0] = sharedClamp[uint(yv+rOff)&2047]
			o[1] = sharedClamp[uint(yv+gOff)&2047]
			o[2] = sharedClamp[uint(yv+bOff)&2047]
			o = o[3:]
		}
	}
}

func (rd *Renderer) upsampleAndConvert4(outputRow []byte) {
	d := &rd.cfg
	outputWidth := d.OutputWidth
	if outputWidth <= 0 || d.NumComponents < 4 {
		return
	}
	switch d.OutColorSpace {
	case domain.CSCMYK, domain.CSYCCK:
		if len(outputRow)/4 < outputWidth {
			return
		}
	case domain.CSRGB:
		if len(outputRow)/3 < outputWidth {
			return
		}
	case domain.CSGrayScale:
		if len(outputRow) < outputWidth {
			return
		}
	default:
		return
	}
	if cap(rd.vRRow) < outputWidth {
		rd.vRRow = make([]int, outputWidth)
	}
	if cap(rd.vCbRow) < outputWidth {
		rd.vCbRow = make([]int, outputWidth)
	}
	if cap(rd.vCrRow) < outputWidth {
		rd.vCrRow = make([]int, outputWidth)
	}
	if cap(rd.vKRow) < outputWidth {
		rd.vKRow = make([]int, outputWidth)
	}

	c0 := rd.vRRow[:outputWidth]
	c1 := rd.vCbRow[:outputWidth]
	c2 := rd.vCrRow[:outputWidth]
	c3 := rd.vKRow[:outputWidth]
	rd.upsampleComponentToInt(0, rd.rowGroup, c0)
	rd.upsampleComponentToInt(1, rd.rowGroup, c1)
	rd.upsampleComponentToInt(2, rd.rowGroup, c2)
	rd.upsampleComponentToInt(3, rd.rowGroup, c3)

	switch d.OutColorSpace {
	case domain.CSCMYK:
		for col := 0; col < outputWidth; col++ {
			c, m, y, k := rd.fourComponentCMYK(c0[col], c1[col], c2[col], c3[col])
			idx := col * 4
			outputRow[idx] = byte(c)
			outputRow[idx+1] = byte(m)
			outputRow[idx+2] = byte(y)
			outputRow[idx+3] = byte(k)
		}
	case domain.CSYCCK:
		for col := 0; col < outputWidth; col++ {
			idx := col * 4
			outputRow[idx] = byte(c0[col])
			outputRow[idx+1] = byte(c1[col])
			outputRow[idx+2] = byte(c2[col])
			outputRow[idx+3] = byte(c3[col])
		}
	case domain.CSRGB:
		for col := 0; col < outputWidth; col++ {
			c, m, y, k := rd.fourComponentCMYK(c0[col], c1[col], c2[col], c3[col])
			r, g, b := rd.cmykToRGB(c, m, y, k)
			idx := col * 3
			outputRow[idx] = byte(r)
			outputRow[idx+1] = byte(g)
			outputRow[idx+2] = byte(b)
		}
	case domain.CSGrayScale:
		for col := 0; col < outputWidth; col++ {
			c, m, y, k := rd.fourComponentCMYK(c0[col], c1[col], c2[col], c3[col])
			r, g, b := rd.cmykToRGB(c, m, y, k)
			outputRow[col] = byte(rgbToGrayInt(r, g, b))
		}
	}
}

func (rd *Renderer) fourComponentCMYK(c0, c1, c2, c3 int) (int, int, int, int) {
	if rd.cfg.JPEGColorSpace == domain.CSYCCK {
		r, g, b := rd.yccToRGBSamples(c0, c1, c2)
		return 255 - r, 255 - g, 255 - b, clampSample(c3)
	}
	return clampSample(c0), clampSample(c1), clampSample(c2), clampSample(c3)
}

func (rd *Renderer) yccToRGBSamples(y, cb, cr int) (int, int, int) {
	y = clampSample(y)
	cb = clampSample(cb)
	cr = clampSample(cr)
	if rd.tables != nil && len(rd.tables.CrR) == 256 && len(rd.tables.CbB) == 256 &&
		len(rd.tables.CbG) == 256 && len(rd.tables.CrG) == 256 {
		t := rd.tables
		r := y + t.CrR[cr]
		g := y + ((t.CbG[cb] + t.CrG[cr]) >> 16)
		b := y + t.CbB[cb]
		return int(rd.clamp[r+rlColorOffset]), int(rd.clamp[g+rlColorOffset]), int(rd.clamp[b+rlColorOffset])
	}
	return ycbcrToRGB(y, cb, cr)
}

func (rd *Renderer) cmykToRGB(c, m, y, k int) (int, int, int) {
	c, m, y, k = clampSample(c), clampSample(m), clampSample(y), clampSample(k)
	if rd.cfg.SawAdobeMarker {
		// Adobe APP14 CMYK/YCCK stores inverted ink values (255 = no ink).
		return (c * k) / 255, (m * k) / 255, (y * k) / 255
	}
	white := 255 - k
	return (255 - c) * white / 255,
		(255 - m) * white / 255,
		(255 - y) * white / 255
}

func ycbcrToRGB(y, cb, cr int) (int, int, int) {
	cb -= 128
	cr -= 128
	r := y + ((91881*cr + 32768) >> 16)
	g := y + ((-22553*cb - 46802*cr + 32768) >> 16)
	b := y + ((116130*cb + 32768) >> 16)
	return clampSample(r), clampSample(g), clampSample(b)
}

func rgbToGrayInt(r, g, b int) int {
	return (19595*r + 38470*g + 7471*b + 1<<15) >> 16
}

func clampSample(v int) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func (rd *Renderer) convertRGBToGray(outputRow []byte) {
	outputWidth := rd.cfg.OutputWidth
	if outputWidth <= 0 || len(outputRow) < outputWidth {
		return
	}
	if cap(rd.vRRow) < outputWidth {
		rd.vRRow = make([]int, outputWidth)
	}
	if cap(rd.vCbRow) < outputWidth {
		rd.vCbRow = make([]int, outputWidth)
	}
	if cap(rd.vCrRow) < outputWidth {
		rd.vCrRow = make([]int, outputWidth)
	}

	red := rd.vRRow[:outputWidth]
	green := rd.vCbRow[:outputWidth]
	blue := rd.vCrRow[:outputWidth]
	rd.upsampleComponentToInt(0, rd.rowGroup, red)
	rd.upsampleComponentToInt(1, rd.rowGroup, green)
	rd.upsampleComponentToInt(2, rd.rowGroup, blue)

	if !rd.hasRGBYTables() {
		if rd.cfg.ColorTransform == domain.CTSubtractGreen {
			for col := 0; col < outputWidth; col++ {
				g := clampSample(green[col])
				r := (red[col] + g - 128) & 0xff
				b := (blue[col] + g - 128) & 0xff
				outputRow[col] = byte(rgbToGrayInt(r, g, b))
			}
			return
		}
		for col := 0; col < outputWidth; col++ {
			outputRow[col] = byte(rgbToGrayInt(clampSample(red[col]), clampSample(green[col]), clampSample(blue[col])))
		}
		return
	}
	ry := rd.tables.RY
	gy := rd.tables.GY
	by := rd.tables.BY
	if rd.cfg.ColorTransform == domain.CTSubtractGreen {
		for col := 0; col < outputWidth; col++ {
			g := green[col]
			r := (red[col] + g - 128) & 0xff
			b := (blue[col] + g - 128) & 0xff
			y := ry[r] + gy[g] + by[b]
			outputRow[col] = byte(y >> 16)
		}
		return
	}
	for col := 0; col < outputWidth; col++ {
		y := ry[red[col]] + gy[green[col]] + by[blue[col]]
		outputRow[col] = byte(y >> 16)
	}
}

func (rd *Renderer) greenContribution(cb, cr int, cbG, crG []int) int {
	return (cbG[cb] + crG[cr]) >> 16
}

func (rd *Renderer) upsampleRGB(outputRow []byte) {
	d := &rd.cfg
	outputWidth := d.OutputWidth
	if outputWidth <= 0 || len(rd.planes) < 3 || len(outputRow)/3 < outputWidth {
		return
	}

	if cap(rd.vRRow) < outputWidth {
		rd.vRRow = make([]int, outputWidth)
	}
	if cap(rd.vCbRow) < outputWidth {
		rd.vCbRow = make([]int, outputWidth)
	}
	if cap(rd.vCrRow) < outputWidth {
		rd.vCrRow = make([]int, outputWidth)
	}

	red := rd.vRRow[:outputWidth]
	green := rd.vCbRow[:outputWidth]
	blue := rd.vCrRow[:outputWidth]
	rd.upsampleComponentToInt(0, rd.rowGroup, red)
	rd.upsampleComponentToInt(1, rd.rowGroup, green)
	rd.upsampleComponentToInt(2, rd.rowGroup, blue)

	if d.ColorTransform == domain.CTSubtractGreen {
		for col := 0; col < outputWidth; col++ {
			g := green[col]
			idx := col * 3
			outputRow[idx] = byte((red[col] + g - 128) & 0xff)
			outputRow[idx+1] = byte(g)
			outputRow[idx+2] = byte((blue[col] + g - 128) & 0xff)
		}
		return
	}
	for col := 0; col < outputWidth; col++ {
		idx := col * 3
		outputRow[idx] = byte(red[col])
		outputRow[idx+1] = byte(green[col])
		outputRow[idx+2] = byte(blue[col])
	}
}

func (rd *Renderer) upsampleThreeComponents(outputRow []byte) {
	outputWidth := rd.cfg.OutputWidth
	if outputWidth <= 0 || len(rd.planes) < 3 || len(outputRow)/3 < outputWidth {
		return
	}
	if cap(rd.vRRow) < outputWidth {
		rd.vRRow = make([]int, outputWidth)
	}
	if cap(rd.vCbRow) < outputWidth {
		rd.vCbRow = make([]int, outputWidth)
	}
	if cap(rd.vCrRow) < outputWidth {
		rd.vCrRow = make([]int, outputWidth)
	}
	c0 := rd.vRRow[:outputWidth]
	c1 := rd.vCbRow[:outputWidth]
	c2 := rd.vCrRow[:outputWidth]
	rd.upsampleComponentToInt(0, rd.rowGroup, c0)
	rd.upsampleComponentToInt(1, rd.rowGroup, c1)
	rd.upsampleComponentToInt(2, rd.rowGroup, c2)
	for col := 0; col < outputWidth; col++ {
		idx := col * 3
		outputRow[idx] = byte(c0[col])
		outputRow[idx+1] = byte(c1[col])
		outputRow[idx+2] = byte(c2[col])
	}
}

func (rd *Renderer) scratchRow(n int) []int {
	if cap(rd.vScratch) < n {
		rd.vScratch = make([]int, n)
	}
	return rd.vScratch[:n]
}

func (rd *Renderer) upsampleComponentToInt(componentIndex, outputRow int, dst []int) {
	d := &rd.cfg
	outputWidth := len(dst)
	if outputWidth == 0 {
		return
	}
	if componentIndex < 0 || componentIndex >= len(d.CompInfo) || componentIndex >= len(rd.planes) {
		clear(dst)
		return
	}
	if outputRow < 0 {
		outputRow = 0
	}
	comp := &d.CompInfo[componentIndex]
	buf := rd.planes[componentIndex]
	if len(buf) == 0 {
		clear(dst)
		return
	}
	fullH := d.MaxHSampFactor * d.MinDCTHScaledSize
	fullV := d.MaxVSampFactor * d.MinDCTVScaledSize
	compH := comp.HSampFactor * comp.DCHScaledSize
	compV := comp.VSampFactor * comp.DCVScaledSize

	if rd.cfg.FancyUpsampling && compH > 0 && compV > 0 && fullH%compH == 0 && fullV%compV == 0 {
		hRatio := ratioOrOne(fullH, compH)
		vRatio := ratioOrOne(fullV, compV)
		if rd.upsampleFancyComponentToInt(componentIndex, hRatio, vRatio, outputRow, dst) {
			return
		}
	}

	srcRowIndex := outputRow
	if fullV > compV && compV > 0 {
		srcRowIndex = (outputRow * compV) / fullV
	}
	if comp.DownsampledHeight > 0 && srcRowIndex >= comp.DownsampledHeight {
		srcRowIndex = comp.DownsampledHeight - 1
	}
	srcRow := rd.planeRow(componentIndex, srcRowIndex)
	if len(srcRow) == 0 {
		for i := range dst {
			dst[i] = 0
		}
		return
	}
	maxCol := len(srcRow) - 1
	if comp.DownsampledWidth > 0 && comp.DownsampledWidth-1 < maxCol {
		maxCol = comp.DownsampledWidth - 1
	}
	for col := 0; col < outputWidth; col++ {
		srcCol := col
		if fullH > compH && compH > 0 {
			srcCol = (col * compH) / fullH
		}
		if srcCol > maxCol {
			srcCol = maxCol
		}
		dst[col] = int(srcRow[srcCol])
	}
}

func (rd *Renderer) upsampleFancyComponentToInt(componentIndex, hRatio, vRatio, outputRow int, dst []int) bool {
	if outputRow < 0 {
		outputRow = 0
	}
	comp := &rd.cfg.CompInfo[componentIndex]
	switch {
	case hRatio == 2 && vRatio == 2:
		c := outputRow / 2
		far := c - 1
		if outputRow&1 == 1 {
			far = c + 1
		}
		nearRow := rd.chromaRow(componentIndex, c)
		farRow := rd.chromaRow(componentIndex, far)
		srcLen := comp.DownsampledWidth
		if srcLen <= 0 || srcLen > len(nearRow) {
			srcLen = len(nearRow)
		}
		if srcLen > len(farRow) {
			srcLen = len(farRow)
		}
		if srcLen <= 2 {
			return false
		}
		scratch := rd.scratchRow(2 * srcLen)
		h2v2Row(scratch, nearRow, farRow, srcLen)
		copyClampedInt(dst, scratch)
		return true
	case hRatio == 2 && vRatio == 1:
		srcRow := rd.chromaRow(componentIndex, outputRow)
		srcLen := comp.DownsampledWidth
		if srcLen <= 0 || srcLen > len(srcRow) {
			srcLen = len(srcRow)
		}
		if srcLen <= 2 {
			return false
		}
		scratch := rd.scratchRow(2 * srcLen)
		h2v1Row(scratch, srcRow, srcLen)
		copyClampedInt(dst, scratch)
		return true
	case hRatio == 1 && vRatio == 2:
		c := outputRow / 2
		far, bias := c-1, 1
		if outputRow&1 == 1 {
			far, bias = c+1, 2
		}
		nearRow := rd.chromaRow(componentIndex, c)
		farRow := rd.chromaRow(componentIndex, far)
		srcLen := comp.DownsampledWidth
		if srcLen <= 0 || srcLen > len(nearRow) {
			srcLen = len(nearRow)
		}
		if srcLen > len(farRow) {
			srcLen = len(farRow)
		}
		if srcLen <= 0 {
			return false
		}
		scratch := rd.scratchRow(srcLen)
		h1v2Row(scratch, nearRow, farRow, srcLen, bias)
		copyClampedInt(dst, scratch)
		return true
	default:
		return false
	}
}

func copyClampedInt(dst, src []int) {
	if len(src) == 0 {
		return
	}
	n := len(dst)
	if len(src) < n {
		n = len(src)
	}
	copy(dst[:n], src[:n])
	last := src[len(src)-1]
	for i := n; i < len(dst); i++ {
		dst[i] = last
	}
}

func ratioOrOne(full, partial int) int {
	if partial <= 0 || full <= partial {
		return 1
	}
	ratio := full / partial
	if ratio < 1 {
		return 1
	}
	return ratio
}
