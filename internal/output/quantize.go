package output

import (
	"context"
	"fmt"
	"image/color"
	"sort"
	"strings"
)

// DitherMode selects the dithering algorithm used while mapping pixels to a
// palette.
type DitherMode int

const (
	DitherDefault DitherMode = iota
	DitherNone
	DitherOrdered
	DitherFS
)

// QuantizeOptions controls CLI-level color quantization.
type QuantizeOptions struct {
	DesiredColors int
	Colormap      *Colormap
	Dither        DitherMode
	OnePass       bool
	Context       context.Context
}

// ParseDitherMode converts a libjpeg-style dither name.
func ParseDitherMode(s string) (DitherMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "default":
		return DitherDefault, nil
	case "none":
		return DitherNone, nil
	case "ordered":
		return DitherOrdered, nil
	case "fs", "floyd-steinberg", "floyd":
		return DitherFS, nil
	default:
		return DitherDefault, fmt.Errorf("unsupported dither mode %q", s)
	}
}

// QuantizeRows maps full pixel rows to palette-index rows and returns the
// colormap used for demapping or indexed output.
func QuantizeRows(rows [][]byte, info *ImageInfo, opts QuantizeOptions) ([][]byte, *Colormap, error) {
	if opts.Context != nil {
		if err := opts.Context.Err(); err != nil {
			return nil, nil, err
		}
	}
	if info == nil {
		return nil, nil, fmt.Errorf("quantize: nil image info")
	}
	if info.Width < 0 || info.Height < 0 {
		return nil, nil, fmt.Errorf("quantize: invalid dimensions %dx%d", info.Width, info.Height)
	}
	if len(rows) != info.Height {
		return nil, nil, fmt.Errorf("quantize: got %d rows, want %d", len(rows), info.Height)
	}

	components, err := quantizeComponents(info.ColorSpace)
	if err != nil {
		return nil, nil, err
	}
	maxInt := int(^uint(0) >> 1)
	if info.Width > maxInt/components-2 {
		return nil, nil, fmt.Errorf("quantize: width %d overflows row stride", info.Width)
	}
	rowStride := info.Width * components
	for i, row := range rows {
		if len(row) < rowStride {
			return nil, nil, fmt.Errorf("quantize: row %d has %d bytes, want at least %d", i, len(row), rowStride)
		}
	}

	cm, err := quantizeColormap(rows, info, opts)
	if err != nil {
		return nil, nil, err
	}
	dither := opts.Dither
	if dither == DitherDefault {
		dither = DitherFS
	}
	if threeComponentQuantizeSpace(info.ColorSpace) && dither == DitherOrdered && (opts.Colormap != nil || !opts.OnePass) {
		dither = DitherFS
	}

	indexed := make([][]byte, info.Height)
	for y := range indexed {
		indexed[y] = make([]byte, info.Width)
	}
	if info.Height == 0 || info.Width == 0 {
		return indexed, cm, nil
	}

	switch dither {
	case DitherNone:
		if err := quantizeNearest(rows, indexed, info, cm, nil, opts.Context); err != nil {
			return nil, nil, err
		}
	case DitherOrdered:
		if err := quantizeOrdered(rows, indexed, info, cm, opts.Context); err != nil {
			return nil, nil, err
		}
	case DitherFS:
		if err := quantizeFloydSteinberg(rows, indexed, info, cm, opts.Context); err != nil {
			return nil, nil, err
		}
	default:
		return nil, nil, fmt.Errorf("quantize: unsupported dither mode %d", dither)
	}

	return indexed, cm, nil
}

func quantizeComponents(cs ColorSpace) (int, error) {
	switch cs {
	case ColorSpaceGrayscale:
		return 1, nil
	case ColorSpaceRGB, ColorSpaceYCbCr, ColorSpaceBigGamutYCbCr:
		return 3, nil
	case ColorSpaceCMYK, ColorSpaceYCCK:
		return 4, nil
	default:
		return 0, fmt.Errorf("quantize: unsupported color space %d", cs)
	}
}

func quantizeColormap(rows [][]byte, info *ImageInfo, opts QuantizeOptions) (*Colormap, error) {
	if opts.Colormap != nil {
		return normalizeColormap(opts.Colormap, info.ColorSpace, info.InvertedCMYK)
	}

	desired := opts.DesiredColors
	if desired == 0 {
		desired = 256
	}
	if desired < 2 {
		return nil, fmt.Errorf("quantize: cannot quantize to fewer than 2 colors")
	}
	if desired > 256 {
		return nil, fmt.Errorf("quantize: cannot quantize to more than 256 colors")
	}
	if opts.Colormap == nil && threeComponentQuantizeSpace(info.ColorSpace) && desired < 8 {
		return nil, fmt.Errorf("quantize: cannot quantize 3-component output to fewer than 8 colors")
	}

	switch info.ColorSpace {
	case ColorSpaceGrayscale:
		return makeGrayPalette(desired), nil
	case ColorSpaceRGB, ColorSpaceYCbCr, ColorSpaceBigGamutYCbCr:
		if !opts.OnePass {
			return makeRGBMedianCutPalette(rows, info, desired, opts.Context)
		}
		return makeRGBPalette(desired), nil
	case ColorSpaceCMYK, ColorSpaceYCCK:
		return makeComponentPalette(4, desired), nil
	default:
		return nil, fmt.Errorf("quantize: unsupported color space %d", info.ColorSpace)
	}
}

func normalizeColormap(cm *Colormap, cs ColorSpace, invertedCMYK bool) (*Colormap, error) {
	if cm.NumColors <= 0 {
		return nil, fmt.Errorf("quantize: empty colormap")
	}
	if cm.NumColors > 256 {
		return nil, fmt.Errorf("quantize: colormap has %d colors, max is 256", cm.NumColors)
	}
	if len(cm.Maps) == 0 {
		return nil, fmt.Errorf("quantize: colormap has no channels")
	}
	for i, m := range cm.Maps {
		if len(m) < cm.NumColors {
			return nil, fmt.Errorf("quantize: colormap channel %d has %d entries, want %d", i, len(m), cm.NumColors)
		}
	}

	switch cs {
	case ColorSpaceGrayscale:
		gray := make([]byte, cm.NumColors)
		if len(cm.Maps) >= 3 {
			for i := 0; i < cm.NumColors; i++ {
				gray[i] = rgbToGray(cm.Maps[0][i], cm.Maps[1][i], cm.Maps[2][i])
			}
		} else {
			copy(gray, cm.Maps[0][:cm.NumColors])
		}
		return &Colormap{Maps: [][]uint8{gray}, NumColors: cm.NumColors}, nil
	case ColorSpaceRGB, ColorSpaceYCbCr, ColorSpaceBigGamutYCbCr:
		c0 := make([]byte, cm.NumColors)
		c1 := make([]byte, cm.NumColors)
		c2 := make([]byte, cm.NumColors)
		if len(cm.Maps) >= 3 {
			if cm.RGBSource && cs == ColorSpaceYCbCr {
				for i := 0; i < cm.NumColors; i++ {
					c0[i], c1[i], c2[i] = color.RGBToYCbCr(cm.Maps[0][i], cm.Maps[1][i], cm.Maps[2][i])
				}
			} else if cm.RGBSource && cs == ColorSpaceBigGamutYCbCr {
				for i := 0; i < cm.NumColors; i++ {
					c0[i], c1[i], c2[i] = rgbToBigGamutYCbCr(cm.Maps[0][i], cm.Maps[1][i], cm.Maps[2][i])
				}
			} else {
				copy(c0, cm.Maps[0][:cm.NumColors])
				copy(c1, cm.Maps[1][:cm.NumColors])
				copy(c2, cm.Maps[2][:cm.NumColors])
			}
		} else {
			if cs == ColorSpaceYCbCr || cs == ColorSpaceBigGamutYCbCr {
				copy(c0, cm.Maps[0][:cm.NumColors])
				for i := 0; i < cm.NumColors; i++ {
					c1[i] = 128
					c2[i] = 128
				}
			} else {
				copy(c0, cm.Maps[0][:cm.NumColors])
				copy(c1, cm.Maps[0][:cm.NumColors])
				copy(c2, cm.Maps[0][:cm.NumColors])
			}
		}
		return &Colormap{Maps: [][]uint8{c0, c1, c2}, NumColors: cm.NumColors}, nil
	case ColorSpaceCMYK, ColorSpaceYCCK:
		c := make([]byte, cm.NumColors)
		m := make([]byte, cm.NumColors)
		y := make([]byte, cm.NumColors)
		k := make([]byte, cm.NumColors)
		switch {
		case len(cm.Maps) >= 4:
			copy(c, cm.Maps[0][:cm.NumColors])
			copy(m, cm.Maps[1][:cm.NumColors])
			copy(y, cm.Maps[2][:cm.NumColors])
			copy(k, cm.Maps[3][:cm.NumColors])
		case len(cm.Maps) >= 3 && cm.RGBSource:
			for i := 0; i < cm.NumColors; i++ {
				ci, mi, yi, ki := color.RGBToCMYK(cm.Maps[0][i], cm.Maps[1][i], cm.Maps[2][i])
				if cs == ColorSpaceYCCK {
					if invertedCMYK {
						c[i], m[i], y[i] = color.RGBToYCbCr(ci, mi, yi)
						k[i] = 255 - ki
					} else {
						c[i], m[i], y[i] = color.RGBToYCbCr(255-ci, 255-mi, 255-yi)
						k[i] = ki
					}
				} else if invertedCMYK {
					c[i], m[i], y[i], k[i] = 255-ci, 255-mi, 255-yi, 255-ki
				} else {
					c[i], m[i], y[i], k[i] = ci, mi, yi, ki
				}
			}
		case len(cm.Maps) >= 3:
			copy(c, cm.Maps[0][:cm.NumColors])
			copy(m, cm.Maps[1][:cm.NumColors])
			copy(y, cm.Maps[2][:cm.NumColors])
		default:
			copy(c, cm.Maps[0][:cm.NumColors])
			copy(m, cm.Maps[0][:cm.NumColors])
			copy(y, cm.Maps[0][:cm.NumColors])
		}
		return &Colormap{Maps: [][]uint8{c, m, y, k}, NumColors: cm.NumColors}, nil
	default:
		return nil, fmt.Errorf("quantize: unsupported color space %d", cs)
	}
}

func threeComponentQuantizeSpace(cs ColorSpace) bool {
	return cs == ColorSpaceRGB || cs == ColorSpaceYCbCr || cs == ColorSpaceBigGamutYCbCr
}

func makeGrayPalette(n int) *Colormap {
	m := make([]byte, n)
	for i := 0; i < n; i++ {
		m[i] = byte((i*255 + (n-1)/2) / (n - 1))
	}
	return &Colormap{Maps: [][]uint8{m}, NumColors: n}
}

func makeRGBPalette(desired int) *Colormap {
	rLevels, gLevels, bLevels := chooseRGBLevels(desired)
	numColors := rLevels * gLevels * bLevels
	r := make([]byte, 0, numColors)
	g := make([]byte, 0, numColors)
	b := make([]byte, 0, numColors)
	for ri := 0; ri < rLevels; ri++ {
		rv := levelValue(ri, rLevels)
		for gi := 0; gi < gLevels; gi++ {
			gv := levelValue(gi, gLevels)
			for bi := 0; bi < bLevels; bi++ {
				r = append(r, rv)
				g = append(g, gv)
				b = append(b, levelValue(bi, bLevels))
			}
		}
	}
	return &Colormap{Maps: [][]uint8{r, g, b}, NumColors: numColors}
}

func makeComponentPalette(components, desired int) *Colormap {
	levels := chooseComponentLevels(components, desired)
	numColors := 1
	for _, level := range levels {
		numColors *= level
	}
	maps := make([][]byte, components)
	for c := range maps {
		maps[c] = make([]byte, 0, numColors)
	}
	values := make([]byte, components)
	var emit func(component int)
	emit = func(component int) {
		if component == components {
			for c, value := range values {
				maps[c] = append(maps[c], value)
			}
			return
		}
		for i := 0; i < levels[component]; i++ {
			values[component] = levelValue(i, levels[component])
			emit(component + 1)
		}
	}
	emit(0)
	return &Colormap{Maps: maps, NumColors: numColors}
}

type rgbHistPoint struct {
	r, g, b          int
	count            int64
	sumR, sumG, sumB int64
}

type rgbColorBox struct {
	points                 []rgbHistPoint
	count                  int64
	sumR, sumG, sumB       int64
	minR, maxR, minG, maxG int
	minB, maxB             int
}

func makeRGBMedianCutPalette(rows [][]byte, info *ImageInfo, desired int, ctx context.Context) (*Colormap, error) {
	points, err := collectRGBHistogram(rows, info, ctx)
	if err != nil {
		return nil, err
	}
	if len(points) == 0 {
		return makeRGBPalette(desired), nil
	}
	if len(points) == 1 {
		p := points[0]
		return &Colormap{
			Maps:      [][]uint8{{byte(p.r)}, {byte(p.g)}, {byte(p.b)}},
			NumColors: 1,
		}, nil
	}

	boxes := []rgbColorBox{newRGBColorBox(points)}
	for len(boxes) < desired {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		idx := selectRGBSplitBox(boxes)
		if idx < 0 {
			break
		}
		left, right, ok := splitRGBBox(boxes[idx])
		if !ok {
			break
		}
		boxes[idx] = left
		boxes = append(boxes, right)
	}

	r := make([]byte, len(boxes))
	g := make([]byte, len(boxes))
	b := make([]byte, len(boxes))
	for i, box := range boxes {
		count := int64(box.count)
		r[i] = byte((box.sumR + count/2) / count)
		g[i] = byte((box.sumG + count/2) / count)
		b[i] = byte((box.sumB + count/2) / count)
	}
	return &Colormap{Maps: [][]uint8{r, g, b}, NumColors: len(boxes)}, nil
}

func collectRGBHistogram(rows [][]byte, info *ImageInfo, ctx context.Context) ([]rgbHistPoint, error) {
	type rgbBin struct {
		count            int64
		sumR, sumG, sumB int64
	}
	bins := make(map[uint16]*rgbBin, rgbHistogramCapacity(info.Width, info.Height))
	for y, row := range rows {
		if ctx != nil && y&15 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		for x := 0; x < info.Width; x++ {
			i := x * 3
			r := row[i]
			g := row[i+1]
			b := row[i+2]
			key := uint16(r>>3)<<11 | uint16(g>>2)<<5 | uint16(b>>3)
			bin := bins[key]
			if bin == nil {
				bin = &rgbBin{}
				bins[key] = bin
			}
			bin.count++
			bin.sumR += int64(r)
			bin.sumG += int64(g)
			bin.sumB += int64(b)
		}
	}

	points := make([]rgbHistPoint, 0, len(bins))
	for _, bin := range bins {
		count := int64(bin.count)
		points = append(points, rgbHistPoint{
			r:     int((bin.sumR + count/2) / count),
			g:     int((bin.sumG + count/2) / count),
			b:     int((bin.sumB + count/2) / count),
			count: bin.count,
			sumR:  bin.sumR,
			sumG:  bin.sumG,
			sumB:  bin.sumB,
		})
	}
	sort.Slice(points, func(i, j int) bool {
		return rgbPointLess(points[i], points[j], 0)
	})
	return points, nil
}

func newRGBColorBox(points []rgbHistPoint) rgbColorBox {
	box := rgbColorBox{
		points: points,
		minR:   255,
		minG:   255,
		minB:   255,
	}
	for _, p := range points {
		box.count += p.count
		box.sumR += p.sumR
		box.sumG += p.sumG
		box.sumB += p.sumB
		if p.r < box.minR {
			box.minR = p.r
		}
		if p.r > box.maxR {
			box.maxR = p.r
		}
		if p.g < box.minG {
			box.minG = p.g
		}
		if p.g > box.maxG {
			box.maxG = p.g
		}
		if p.b < box.minB {
			box.minB = p.b
		}
		if p.b > box.maxB {
			box.maxB = p.b
		}
	}
	return box
}

func selectRGBSplitBox(boxes []rgbColorBox) int {
	best := -1
	var bestScore int64
	for i, box := range boxes {
		if len(box.points) < 2 {
			continue
		}
		score := int64(box.splitRangeScore()) * int64(box.count)
		if best < 0 || score > bestScore || score == bestScore && box.count > boxes[best].count {
			best = i
			bestScore = score
		}
	}
	return best
}

func splitRGBBox(box rgbColorBox) (rgbColorBox, rgbColorBox, bool) {
	if len(box.points) < 2 {
		return rgbColorBox{}, rgbColorBox{}, false
	}
	axis := box.splitAxis()
	sort.Slice(box.points, func(i, j int) bool {
		return rgbPointLess(box.points[i], box.points[j], axis)
	})

	half := box.count / 2
	var acc int64
	split := 1
	for i, p := range box.points {
		acc += p.count
		if acc >= half {
			split = i + 1
			break
		}
	}
	if split <= 0 {
		split = 1
	}
	if split >= len(box.points) {
		split = len(box.points) / 2
	}
	if split <= 0 || split >= len(box.points) {
		return rgbColorBox{}, rgbColorBox{}, false
	}
	return newRGBColorBox(box.points[:split]), newRGBColorBox(box.points[split:]), true
}

func (box rgbColorBox) splitAxis() int {
	rRange := (box.maxR - box.minR) * 2
	gRange := (box.maxG - box.minG) * 3
	bRange := box.maxB - box.minB
	if gRange >= rRange && gRange >= bRange {
		return 1
	}
	if rRange >= bRange {
		return 0
	}
	return 2
}

func (box rgbColorBox) splitRangeScore() int {
	rRange := (box.maxR - box.minR) * 2
	gRange := (box.maxG - box.minG) * 3
	bRange := box.maxB - box.minB
	if gRange >= rRange && gRange >= bRange {
		return gRange
	}
	if rRange >= bRange {
		return rRange
	}
	return bRange
}

func rgbPointLess(a, b rgbHistPoint, axis int) bool {
	switch axis {
	case 1:
		if a.g != b.g {
			return a.g < b.g
		}
	case 2:
		if a.b != b.b {
			return a.b < b.b
		}
	default:
		if a.r != b.r {
			return a.r < b.r
		}
	}
	if a.r != b.r {
		return a.r < b.r
	}
	if a.g != b.g {
		return a.g < b.g
	}
	return a.b < b.b
}

func chooseRGBLevels(desired int) (int, int, int) {
	bestR, bestG, bestB := 2, 1, 1
	bestProduct := 2
	bestScore := minInt()
	maxLevel := 16
	for r := 1; r <= maxLevel; r++ {
		for g := 1; g <= maxLevel; g++ {
			for b := 1; b <= maxLevel; b++ {
				product := r * g * b
				if product < 2 || product > desired {
					continue
				}
				score := product*1000 + g*8 - absInt(r-g)*4 - absInt(g-b)*4
				if product > bestProduct || product == bestProduct && score > bestScore {
					bestR, bestG, bestB = r, g, b
					bestProduct = product
					bestScore = score
				}
			}
		}
	}
	return bestR, bestG, bestB
}

func chooseComponentLevels(components, desired int) []int {
	levels := make([]int, components)
	for i := range levels {
		levels[i] = 1
	}
	if components <= 0 || desired <= 1 {
		return levels
	}
	levels[0] = 2
	product := 2
	for {
		best := -1
		for i := 0; i < components; i++ {
			nextProduct := product / levels[i] * (levels[i] + 1)
			if nextProduct > desired {
				continue
			}
			if best < 0 || levels[i] < levels[best] {
				best = i
			}
		}
		if best < 0 {
			return levels
		}
		product = product / levels[best] * (levels[best] + 1)
		levels[best]++
	}
}

func levelValue(i, levels int) byte {
	if levels <= 1 {
		return 128
	}
	return byte((i*255 + (levels-1)/2) / (levels - 1))
}

func quantizeNearest(rows, indexed [][]byte, info *ImageInfo, cm *Colormap, adjusted func(x, y int, p []int), ctx context.Context) error {
	const maxQuantCache = 65536
	cache := make(map[uint32]byte)
	pixel := make([]int, 3)
	if info.ColorSpace == ColorSpaceCMYK || info.ColorSpace == ColorSpaceYCCK {
		return quantizeNearestComponents(rows, indexed, info, cm, adjusted, 4, ctx)
	}
	for y, row := range rows {
		if ctx != nil && y&15 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		out := indexed[y]
		if info.ColorSpace == ColorSpaceGrayscale {
			for x := 0; x < info.Width; x++ {
				pixel[0] = int(row[x])
				if adjusted != nil {
					adjusted(x, y, pixel[:1])
				}
				out[x] = nearestGray(pixel[0], cm)
			}
			continue
		}

		for x := 0; x < info.Width; x++ {
			i := x * 3
			pixel[0] = int(row[i])
			pixel[1] = int(row[i+1])
			pixel[2] = int(row[i+2])
			if adjusted != nil {
				adjusted(x, y, pixel)
				out[x] = nearestRGB(pixel[0], pixel[1], pixel[2], cm)
				continue
			}
			key := uint32(row[i])<<16 | uint32(row[i+1])<<8 | uint32(row[i+2])
			if idx, ok := cache[key]; ok {
				out[x] = idx
				continue
			}
			idx := nearestRGB(pixel[0], pixel[1], pixel[2], cm)
			if len(cache) < maxQuantCache {
				cache[key] = idx
			}
			out[x] = idx
		}
	}
	return nil
}

func quantizeNearestComponents(rows, indexed [][]byte, info *ImageInfo, cm *Colormap, adjusted func(x, y int, p []int), components int, ctx context.Context) error {
	pixel := make([]int, components)
	for y, row := range rows {
		if ctx != nil && y&15 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		out := indexed[y]
		for x := 0; x < info.Width; x++ {
			i := x * components
			for c := 0; c < components; c++ {
				pixel[c] = int(row[i+c])
			}
			if adjusted != nil {
				adjusted(x, y, pixel)
			}
			out[x] = nearestComponents(pixel, cm)
		}
	}
	return nil
}

func quantizeOrdered(rows, indexed [][]byte, info *ImageInfo, cm *Colormap, ctx context.Context) error {
	levels := orderedDitherLevels(cm)
	return quantizeNearest(rows, indexed, info, cm, func(x, y int, p []int) {
		for i := range p {
			p[i] = clamp8(p[i] + orderedDitherAdjust(levels[i], x, y))
		}
	}, ctx)
}

func orderedDitherLevels(cm *Colormap) []int {
	if cm == nil || len(cm.Maps) == 0 {
		return []int{2, 2, 2}
	}
	levels := make([]int, len(cm.Maps))
	for i, m := range cm.Maps {
		seen := make(map[byte]struct{}, cm.NumColors)
		for j := 0; j < cm.NumColors && j < len(m); j++ {
			seen[m[j]] = struct{}{}
		}
		levels[i] = len(seen)
		if levels[i] < 2 {
			levels[i] = 1
		}
	}
	return levels
}

func orderedDitherAdjust(levels, x, y int) int {
	if levels <= 1 {
		return 0
	}
	const cells = 16 * 16
	fill := ijgBaseDitherMatrix[y&15][x&15]
	num := (cells - 1 - 2*fill) * 255
	den := 2 * cells * (levels - 1)
	return num / den
}

var ijgBaseDitherMatrix = [16][16]int{
	{0, 192, 48, 240, 12, 204, 60, 252, 3, 195, 51, 243, 15, 207, 63, 255},
	{128, 64, 176, 112, 140, 76, 188, 124, 131, 67, 179, 115, 143, 79, 191, 127},
	{32, 224, 16, 208, 44, 236, 28, 220, 35, 227, 19, 211, 47, 239, 31, 223},
	{160, 96, 144, 80, 172, 108, 156, 92, 163, 99, 147, 83, 175, 111, 159, 95},
	{8, 200, 56, 248, 4, 196, 52, 244, 11, 203, 59, 251, 7, 199, 55, 247},
	{136, 72, 184, 120, 132, 68, 180, 116, 139, 75, 187, 123, 135, 71, 183, 119},
	{40, 232, 24, 216, 36, 228, 20, 212, 43, 235, 27, 219, 39, 231, 23, 215},
	{168, 104, 152, 88, 164, 100, 148, 84, 171, 107, 155, 91, 167, 103, 151, 87},
	{2, 194, 50, 242, 14, 206, 62, 254, 1, 193, 49, 241, 13, 205, 61, 253},
	{130, 66, 178, 114, 142, 78, 190, 126, 129, 65, 177, 113, 141, 77, 189, 125},
	{34, 226, 18, 210, 46, 238, 30, 222, 33, 225, 17, 209, 45, 237, 29, 221},
	{162, 98, 146, 82, 174, 110, 158, 94, 161, 97, 145, 81, 173, 109, 157, 93},
	{10, 202, 58, 250, 6, 198, 54, 246, 9, 201, 57, 249, 5, 197, 53, 245},
	{138, 74, 186, 122, 134, 70, 182, 118, 137, 73, 185, 121, 133, 69, 181, 117},
	{42, 234, 26, 218, 38, 230, 22, 214, 41, 233, 25, 217, 37, 229, 21, 213},
	{170, 106, 154, 90, 166, 102, 150, 86, 169, 105, 153, 89, 165, 101, 149, 85},
}

func quantizeFloydSteinberg(rows, indexed [][]byte, info *ImageInfo, cm *Colormap, ctx context.Context) error {
	width := info.Width
	if info.ColorSpace == ColorSpaceGrayscale {
		curr := make([]int, width+2)
		next := make([]int, width+2)
		for y, row := range rows {
			if ctx != nil && y&15 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			out := indexed[y]
			for x := 0; x < width; x++ {
				old := clamp8(int(row[x]) + divRound(curr[x+1], 16))
				idx := nearestGray(old, cm)
				out[x] = idx
				newValue := int(cm.Maps[0][idx])
				err := old - newValue
				curr[x+2] += err * 7
				next[x] += err * 3
				next[x+1] += err * 5
				next[x+2] += err
			}
			curr, next = next, curr
			clear(next)
		}
		return nil
	}
	if info.ColorSpace == ColorSpaceCMYK || info.ColorSpace == ColorSpaceYCCK {
		return quantizeFloydSteinbergComponents(rows, indexed, info, cm, 4, ctx)
	}

	curr := make([][3]int, width+2)
	next := make([][3]int, width+2)
	for y, row := range rows {
		if ctx != nil && y&15 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		out := indexed[y]
		for x := 0; x < width; x++ {
			i := x * 3
			oldR := clamp8(int(row[i]) + divRound(curr[x+1][0], 16))
			oldG := clamp8(int(row[i+1]) + divRound(curr[x+1][1], 16))
			oldB := clamp8(int(row[i+2]) + divRound(curr[x+1][2], 16))
			idx := nearestRGB(oldR, oldG, oldB, cm)
			out[x] = idx
			errR := oldR - int(cm.Maps[0][idx])
			errG := oldG - int(cm.Maps[1][idx])
			errB := oldB - int(cm.Maps[2][idx])
			addRGBError(curr, x+2, errR, errG, errB, 7)
			addRGBError(next, x, errR, errG, errB, 3)
			addRGBError(next, x+1, errR, errG, errB, 5)
			addRGBError(next, x+2, errR, errG, errB, 1)
		}
		curr, next = next, curr
		clear(next)
	}
	return nil
}

func quantizeFloydSteinbergComponents(rows, indexed [][]byte, info *ImageInfo, cm *Colormap, components int, ctx context.Context) error {
	width := info.Width
	curr := make([]int, (width+2)*components)
	next := make([]int, (width+2)*components)
	pixel := make([]int, components)
	for y, row := range rows {
		if ctx != nil && y&15 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		out := indexed[y]
		for x := 0; x < width; x++ {
			i := x * components
			for c := 0; c < components; c++ {
				pixel[c] = clamp8(int(row[i+c]) + divRound(curr[(x+1)*components+c], 16))
			}
			idx := nearestComponents(pixel, cm)
			out[x] = idx
			for c := 0; c < components; c++ {
				err := pixel[c] - int(cm.Maps[c][idx])
				curr[(x+2)*components+c] += err * 7
				next[x*components+c] += err * 3
				next[(x+1)*components+c] += err * 5
				next[(x+2)*components+c] += err
			}
		}
		curr, next = next, curr
		clear(next)
	}
	return nil
}

func addRGBError(buf [][3]int, idx, r, g, b, weight int) {
	buf[idx][0] += r * weight
	buf[idx][1] += g * weight
	buf[idx][2] += b * weight
}

func nearestGray(v int, cm *Colormap) byte {
	v = clamp8(v)
	bestIdx := 0
	bestDist := maxInt()
	m := cm.Maps[0]
	for i := 0; i < cm.NumColors; i++ {
		d := absInt(v - int(m[i]))
		if d < bestDist {
			bestDist = d
			bestIdx = i
		}
	}
	return byte(bestIdx)
}

func nearestRGB(r, g, b int, cm *Colormap) byte {
	r = clamp8(r)
	g = clamp8(g)
	b = clamp8(b)
	bestIdx := 0
	bestDist := maxInt()
	mr := cm.Maps[0]
	mg := cm.Maps[1]
	mb := cm.Maps[2]
	for i := 0; i < cm.NumColors; i++ {
		dr := r - int(mr[i])
		dg := g - int(mg[i])
		db := b - int(mb[i])
		dist := dr*dr + dg*dg + db*db
		if dist < bestDist {
			bestDist = dist
			bestIdx = i
		}
	}
	return byte(bestIdx)
}

func nearestComponents(samples []int, cm *Colormap) byte {
	bestIdx := 0
	bestDist := maxInt()
	for i := 0; i < cm.NumColors; i++ {
		dist := 0
		for c, sample := range samples {
			d := clamp8(sample) - int(cm.Maps[c][i])
			dist += d * d
		}
		if dist < bestDist {
			bestDist = dist
			bestIdx = i
		}
	}
	return byte(bestIdx)
}

func rgbToGray(r, g, b byte) byte {
	const (
		redScale   = 19595
		greenScale = 38470
		blueScale  = 7471
		oneHalf    = 1 << 15
	)
	y := redScale*int(r) + greenScale*int(g) + blueScale*int(b) + oneHalf
	return byte(y >> 16)
}

func clamp8(v int) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func divRound(v, denom int) int {
	if v >= 0 {
		return (v + denom/2) / denom
	}
	return -((-v + denom/2) / denom)
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func maxInt() int {
	return int(^uint(0) >> 1)
}

func minInt() int {
	return -maxInt() - 1
}

func minInt2(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func rgbHistogramCapacity(width, height int) int {
	if width <= 0 || height <= 0 {
		return 0
	}
	if width > maxInt()/height {
		return 32768
	}
	return minInt2(width*height, 32768)
}
