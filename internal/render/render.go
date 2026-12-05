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
const rlColorOffset = domain.RangeSubset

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
}

// Renderer produces output rows from component planes. It reuses scratch
// buffers between rows and is not safe for concurrent use.
type Renderer struct {
	cfg    Config
	tables *colorconv.Tables
	clamp  []byte

	planes   [][][]byte // [component][row][column]
	rowGroup int

	vCbRow, vCrRow, vRRow, vKRow []int

	convert        convertFunc // row conversion chosen once by selectConverter
	hRatio, vRatio int         // chroma replication factors (1 without subsampling)
}

// New returns a Renderer for cfg using the given color conversion tables.
func New(cfg Config, tables *colorconv.Tables) *Renderer {
	rd := &Renderer{cfg: cfg, tables: tables, clamp: clampTable(), hRatio: 1, vRatio: 1}
	if cfg.NumComponents >= 3 && len(cfg.CompInfo) >= 2 {
		rd.hRatio = chromaRatio(&rd.cfg, 0)
		rd.vRatio = chromaRatio(&rd.cfg, 1)
	}
	rd.convert = selectConverter(&rd.cfg)
	return rd
}

// Row renders output row number rowGroup of the image from planes
// ([component][row][column]) into outputRow.
func (rd *Renderer) Row(planes [][][]byte, rowGroup int, outputRow []byte) {
	rd.planes = planes
	rd.rowGroup = rowGroup
	rd.convert(rd, outputRow)
}

var sharedClamp = func() []byte {
	t := make([]byte, 1024+2*rlColorOffset)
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
func clampTable() []byte { return sharedClamp }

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
	case cfg.OutputComponents == 1 && cfg.JPEGColorSpace == domain.CSRGB && cfg.NumComponents >= 3:
		return (*Renderer).convertRGBToGray
	case cfg.OutputComponents == 1:
		return (*Renderer).copyLuma
	case cfg.NumComponents == 4:
		return (*Renderer).upsampleAndConvert4
	case rgbPassthrough:
		return (*Renderer).upsampleRGB
	case yccPassthrough:
		return (*Renderer).upsampleThreeComponents
	case cfg.NumComponents < 3:
		return (*Renderer).grayToRGB
	case cfg.FancyUpsampling && fancyChroma(cfg) == fancyH2V2:
		return (*Renderer).yccFancyH2V2ToRGB
	case cfg.FancyUpsampling && fancyChroma(cfg) == fancyH2V1:
		return (*Renderer).yccFancyH2V1ToRGB
	case cfg.FancyUpsampling && fancyChroma(cfg) == fancyH1V2:
		return (*Renderer).yccFancyH1V2ToRGB
	default:
		return (*Renderer).yccReplicateToRGB
	}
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
	case h == 1 && v == 2:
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

// clampedRow returns plane row r, clamped to the last available row.
func clampedRow(plane [][]byte, r int) []byte {
	if r >= len(plane) {
		r = len(plane) - 1
	}
	return plane[r]
}

// copyLuma outputs the luma plane unchanged (grayscale output).
func (rd *Renderer) copyLuma(out []byte) {
	src := clampedRow(rd.planes[0], rd.rowGroup)
	n := rd.cfg.OutputWidth
	if n > len(src) {
		n = len(src)
	}
	copy(out[:n], src[:n])
}

// grayToRGB replicates the single component into R, G and B.
func (rd *Renderer) grayToRGB(out []byte) {
	y := clampedRow(rd.planes[0], rd.rowGroup)
	for col := 0; col < rd.cfg.OutputWidth; col++ {
		v := y[col]
		out[col*3], out[col*3+1], out[col*3+2] = v, v, v
	}
}

// putRGB converts one YCbCr sample to RGB through the lookup tables and
// stores it at pixel col of out.
func (rd *Renderer) putRGB(out []byte, col, y, cb, cr int) {
	t := rd.tables
	r := y + t.CrR[cr]
	g := y + rd.greenContribution(cb, cr, t.CbG, t.CrG)
	b := y + t.CbB[cb]
	idx := col * 3
	out[idx] = rd.clamp[r+rlColorOffset]
	out[idx+1] = rd.clamp[g+rlColorOffset]
	out[idx+2] = rd.clamp[b+rlColorOffset]
}

// yccReplicateToRGB converts YCbCr to RGB, replicating each chroma sample over
// its hRatio x vRatio luma samples (all of 4:4:4, 4:2:2, 4:4:0, 4:2:0, 4:1:1
// without the fancy filter).
func (rd *Renderer) yccReplicateToRGB(out []byte) {
	yRow := rd.rowGroup
	if yRow >= len(rd.planes[0]) {
		yRow = len(rd.planes[0]) - 1
	}
	yData := rd.planes[0][yRow]
	hRatio, vRatio := rd.hRatio, rd.vRatio
	cbRow := clampedRow(rd.planes[1], yRow/vRatio)
	crRow := clampedRow(rd.planes[2], yRow/vRatio)
	rd.replicateRow(out, yData, cbRow, crRow, hRatio)
}

// replicateRow is the inner loop of yccReplicateToRGB. The chroma terms of the
// conversion do not depend on luma, so they are looked up once per chroma
// sample and reused for the hRatio luma samples it covers; the result is
// identical to calling putRGB for every pixel.
func (rd *Renderer) replicateRow(out, yData, cbRow, crRow []byte, hRatio int) {
	width := rd.cfg.OutputWidth
	t := rd.tables
	crR, cbB, cbG, crG := t.CrR, t.CbB, t.CbG, t.CrG
	clamp := rd.clamp
	last := len(cbRow) - 1
	yData = yData[:width]
	out = out[:width*3]
	px := 0
	for c := 0; px < width; c++ {
		cc := c
		if cc > last {
			cc = last
		}
		cb, cr := int(cbRow[cc]), int(crRow[cc])
		rOff := crR[cr] + rlColorOffset
		gOff := ((cbG[cb] + crG[cr]) >> 16) + rlColorOffset
		bOff := cbB[cb] + rlColorOffset
		end := px + hRatio
		if end > width {
			end = width
		}
		for ; px < end; px++ {
			y := int(yData[px])
			o := out[px*3 : px*3+3 : px*3+3]
			o[0] = clamp[y+rOff]
			o[1] = clamp[y+gOff]
			o[2] = clamp[y+bOff]
		}
	}
}

// chromaRow returns the real (unpadded) chroma row r of plane p, clamped to
// the rows that exist: libjpeg replicates the first and last real row for the
// context above the image and below it.
func (rd *Renderer) chromaRow(p int, r int) []byte {
	plane := rd.planes[p]
	if last := rd.cfg.CompInfo[p].DownsampledHeight - 1; last >= 0 && r > last {
		r = last
	}
	if r < 0 {
		r = 0
	}
	return clampedRow(plane, r)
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
	t := rd.tables
	crR, cbB, cbG, crG := t.CrR, t.CbB, t.CbG, t.CrG
	clamp := rd.clamp
	last := len(cbUp) - 1
	yData = yData[:width]
	out = out[:width*3]
	for col := 0; col < width; col++ {
		u := col
		if u > last {
			u = last
		}
		cb, cr := cbUp[u], crUp[u]
		y := int(yData[col])
		o := out[col*3 : col*3+3 : col*3+3]
		o[0] = clamp[y+crR[cr]+rlColorOffset]
		o[1] = clamp[y+((cbG[cb]+crG[cr])>>16)+rlColorOffset]
		o[2] = clamp[y+cbB[cb]+rlColorOffset]
	}
}

func (rd *Renderer) lumaRow() (yRow int, yData []byte) {
	yRow = rd.rowGroup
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
// "fancy" triangle filter.
func (rd *Renderer) yccFancyH2V2ToRGB(out []byte) {
	yRow, yData := rd.lumaRow()
	c := yRow / 2
	far := c - 1
	if yRow&1 == 1 {
		far = c + 1
	}
	srcLen := rd.cfg.CompInfo[1].DownsampledWidth
	cbUp, crUp := rd.scratchChroma(2 * srcLen)
	h2v2Row(cbUp, rd.chromaRow(1, c), rd.chromaRow(1, far), srcLen)
	h2v2Row(crUp, rd.chromaRow(2, c), rd.chromaRow(2, far), srcLen)
	rd.emitUpsampled(out, yData, cbUp, crUp)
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
// libjpeg h2v1 fancy filter.
func (rd *Renderer) yccFancyH2V1ToRGB(out []byte) {
	yRow, yData := rd.lumaRow()
	srcLen := rd.cfg.CompInfo[1].DownsampledWidth
	cbUp, crUp := rd.scratchChroma(2 * srcLen)
	h2v1Row(cbUp, rd.chromaRow(1, yRow), srcLen)
	h2v1Row(crUp, rd.chromaRow(2, yRow), srcLen)
	rd.emitUpsampled(out, yData, cbUp, crUp)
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
// libjpeg-turbo h1v2 fancy filter.
func (rd *Renderer) yccFancyH1V2ToRGB(out []byte) {
	yRow, yData := rd.lumaRow()
	c := yRow / 2
	far, bias := c-1, 1
	if yRow&1 == 1 {
		far, bias = c+1, 2
	}
	n := rd.cfg.CompInfo[1].DownsampledWidth
	cbUp, crUp := rd.scratchChroma(n)
	h1v2Row(cbUp, rd.chromaRow(1, c), rd.chromaRow(1, far), n, bias)
	h1v2Row(crUp, rd.chromaRow(2, c), rd.chromaRow(2, far), n, bias)
	rd.emitUpsampled(out, yData, cbUp, crUp)
}

func (rd *Renderer) upsampleAndConvert4(outputRow []byte) {
	d := &rd.cfg
	outputWidth := d.OutputWidth
	if d.NumComponents < 4 {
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
			r, g, b := cmykToRGB(c, m, y, k)
			idx := col * 3
			outputRow[idx] = byte(r)
			outputRow[idx+1] = byte(g)
			outputRow[idx+2] = byte(b)
		}
	case domain.CSGrayScale:
		for col := 0; col < outputWidth; col++ {
			c, m, y, k := rd.fourComponentCMYK(c0[col], c1[col], c2[col], c3[col])
			r, g, b := cmykToRGB(c, m, y, k)
			outputRow[col] = byte(rgbToGrayInt(r, g, b))
		}
	}
}

func (rd *Renderer) fourComponentCMYK(c0, c1, c2, c3 int) (int, int, int, int) {
	if rd.cfg.JPEGColorSpace == domain.CSYCCK {
		r, g, b := ycbcrToRGB(c0, c1, c2)
		return 255 - r, 255 - g, 255 - b, c3
	}
	return clampSample(c0), clampSample(c1), clampSample(c2), clampSample(c3)
}

func ycbcrToRGB(y, cb, cr int) (int, int, int) {
	cb -= 128
	cr -= 128
	r := y + ((91881*cr + 32768) >> 16)
	g := y + ((-22554*cb - 46802*cr + 32768) >> 16)
	b := y + ((116130*cb + 32768) >> 16)
	return clampSample(r), clampSample(g), clampSample(b)
}

func cmykToRGB(c, m, y, k int) (int, int, int) {
	white := 255 - clampSample(k)
	return (255 - clampSample(c)) * white / 255,
		(255 - clampSample(m)) * white / 255,
		(255 - clampSample(y)) * white / 255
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

	if cap(rd.vCbRow) < outputWidth {
		rd.vCbRow = make([]int, outputWidth)
	}
	if cap(rd.vCrRow) < outputWidth {
		rd.vCrRow = make([]int, outputWidth)
	}

	green := rd.vCbRow[:outputWidth]
	blue := rd.vCrRow[:outputWidth]
	rd.upsampleComponentToInt(1, rd.rowGroup, green)
	rd.upsampleComponentToInt(2, rd.rowGroup, blue)

	redRow := rd.planes[0][clampIndex(rd.rowGroup, len(rd.planes[0]))]
	if d.ColorTransform == domain.CTSubtractGreen {
		for col := 0; col < outputWidth; col++ {
			rCol := col
			if rCol >= len(redRow) {
				rCol = len(redRow) - 1
			}
			g := green[col]
			idx := col * 3
			outputRow[idx] = byte((int(redRow[rCol]) + g - 128) & 0xff)
			outputRow[idx+1] = byte(g)
			outputRow[idx+2] = byte((blue[col] + g - 128) & 0xff)
		}
		return
	}
	for col := 0; col < outputWidth; col++ {
		rCol := col
		if rCol >= len(redRow) {
			rCol = len(redRow) - 1
		}
		idx := col * 3
		outputRow[idx] = redRow[rCol]
		outputRow[idx+1] = byte(green[col])
		outputRow[idx+2] = byte(blue[col])
	}
}

func (rd *Renderer) upsampleThreeComponents(outputRow []byte) {
	outputWidth := rd.cfg.OutputWidth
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

func (rd *Renderer) upsampleComponentToInt(componentIndex, outputRow int, dst []int) {
	d := &rd.cfg
	comp := &d.CompInfo[componentIndex]
	buf := rd.planes[componentIndex]
	outputWidth := len(dst)
	fullH := d.MaxHSampFactor * d.MinDCTHScaledSize
	fullV := d.MaxVSampFactor * d.MinDCTVScaledSize
	compH := comp.HSampFactor * comp.DCHScaledSize
	compV := comp.VSampFactor * comp.DCVScaledSize
	hRatio := ratioOrOne(fullH, compH)
	vRatio := ratioOrOne(fullV, compV)
	hUpsample := hRatio > 1
	vUpsample := vRatio > 1

	if hRatio == 2 && vRatio == 2 && rd.cfg.FancyUpsampling {
		rd.upsampleH2V2FancyComponentToInt(buf, outputRow, dst)
		return
	}

	srcRowIndex := outputRow
	if vUpsample {
		srcRowIndex = outputRow / vRatio
	}
	srcRow := buf[clampIndex(srcRowIndex, len(buf))]
	for col := 0; col < outputWidth; col++ {
		srcCol := col
		if hUpsample {
			srcCol = col / hRatio
		}
		if srcCol >= len(srcRow) {
			srcCol = len(srcRow) - 1
		}
		dst[col] = int(srcRow[srcCol])
	}
}

func (rd *Renderer) upsampleH2V2FancyComponentToInt(buf [][]byte, outputRow int, dst []int) {
	srcRowIndex := outputRow >> 1
	if srcRowIndex >= len(buf) {
		srcRowIndex = len(buf) - 1
	}
	nearRow := srcRowIndex
	var farRow int
	if (outputRow & 1) == 0 {
		farRow = srcRowIndex - 1
		if farRow < 0 {
			farRow = 0
		}
	} else {
		farRow = srcRowIndex + 1
		if farRow >= len(buf) {
			farRow = len(buf) - 1
		}
	}

	near := buf[nearRow]
	far := buf[farRow]
	srcLen := len(near)
	dstLen := srcLen * 2
	if dstLen > len(dst) {
		dstLen = len(dst)
	}
	if srcLen == 0 || dstLen == 0 {
		return
	}

	thisColsum := int(near[0])*3 + int(far[0])
	var nextColsum int
	if srcLen > 1 {
		nextColsum = int(near[1])*3 + int(far[1])
	}
	dst[0] = (thisColsum*4 + 8) >> 4
	if dstLen > 1 {
		dst[1] = (thisColsum*3 + nextColsum + 7) >> 4
	}
	lastColsum := thisColsum
	thisColsum = nextColsum

	for srcCol := 1; srcCol < srcLen-1; srcCol++ {
		if srcCol*2+1 >= dstLen {
			break
		}
		nextColsum = int(near[srcCol+1])*3 + int(far[srcCol+1])
		dst[srcCol*2] = (thisColsum*3 + lastColsum + 8) >> 4
		dst[srcCol*2+1] = (thisColsum*3 + nextColsum + 7) >> 4
		lastColsum = thisColsum
		thisColsum = nextColsum
	}

	if srcLen > 1 && dstLen >= 2 {
		lastIdx := dstLen - 1
		dst[lastIdx-1] = (thisColsum*3 + lastColsum + 8) >> 4
		dst[lastIdx] = (thisColsum*4 + 7) >> 4
	}

	for col := dstLen; col < len(dst); col++ {
		dst[col] = dst[dstLen-1]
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

func clampIndex(idx, length int) int {
	if idx < 0 {
		return 0
	}
	if idx >= length {
		return length - 1
	}
	return idx
}
