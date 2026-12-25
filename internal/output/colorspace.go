package output

import (
	"fmt"
	"image/color"
	"io"
)

func colorSpaceCanWriteRGB(cs ColorSpace) bool {
	switch cs {
	case ColorSpaceRGB, ColorSpaceYCbCr, ColorSpaceBigGamutYCbCr, ColorSpaceCMYK, ColorSpaceYCCK:
		return true
	default:
		return false
	}
}

func validateWriterStart(w io.Writer, info *ImageInfo, name string) error {
	if w == nil {
		return fmt.Errorf("%s: nil output writer", name)
	}
	if info == nil {
		return fmt.Errorf("%s: nil image info", name)
	}
	if info.Width <= 0 || info.Height <= 0 {
		return fmt.Errorf("%s: invalid image dimensions %dx%d", name, info.Width, info.Height)
	}
	return nil
}

func expectedInputRowBytes(info *ImageInfo) (int, error) {
	if info == nil || info.Width < 0 {
		return 0, fmt.Errorf("output: invalid image info")
	}
	if info.QuantizeColors && info.Colormap != nil {
		return info.Width, nil
	}
	var ch int
	switch info.ColorSpace {
	case ColorSpaceGrayscale:
		ch = 1
	case ColorSpaceRGB, ColorSpaceYCbCr, ColorSpaceBigGamutYCbCr:
		ch = 3
	case ColorSpaceCMYK, ColorSpaceYCCK:
		ch = 4
	default:
		return 0, fmt.Errorf("output: unsupported color space %d", info.ColorSpace)
	}
	maxInt := int(^uint(0) >> 1)
	if info.Width > maxInt/ch {
		return 0, fmt.Errorf("output: row stride overflow for width %d", info.Width)
	}
	return info.Width * ch, nil
}

func validateColormapForSpace(cm *Colormap, cs ColorSpace, name string) error {
	if cm == nil {
		return fmt.Errorf("%s: missing colormap for quantized output", name)
	}
	if cm.NumColors <= 0 || cm.NumColors > 256 {
		return fmt.Errorf("%s: invalid colormap size %d", name, cm.NumColors)
	}
	minCh := 1
	switch cs {
	case ColorSpaceRGB, ColorSpaceYCbCr, ColorSpaceBigGamutYCbCr:
		minCh = 3
	case ColorSpaceCMYK, ColorSpaceYCCK:
		minCh = 4
	}
	if len(cm.Maps) < minCh {
		return fmt.Errorf("%s: colormap has %d channels, want at least %d", name, len(cm.Maps), minCh)
	}
	for c := 0; c < minCh; c++ {
		if len(cm.Maps[c]) < cm.NumColors {
			return fmt.Errorf("%s: colormap channel %d has %d entries, want at least %d", name, c, len(cm.Maps[c]), cm.NumColors)
		}
	}
	return nil
}

func rgbScanline(line []byte, width int, cs ColorSpace, invertedCMYK bool) []byte {
	switch cs {
	case ColorSpaceRGB:
		return line[:width*3]
	case ColorSpaceYCbCr, ColorSpaceBigGamutYCbCr:
		out := make([]byte, width*3)
		for i := 0; i < width; i++ {
			s := i * 3
			if cs == ColorSpaceBigGamutYCbCr {
				out[s], out[s+1], out[s+2] = bigGamutYCbCrToRGB(line[s], line[s+1], line[s+2])
			} else {
				out[s], out[s+1], out[s+2] = color.YCbCrToRGB(line[s], line[s+1], line[s+2])
			}
		}
		return out
	case ColorSpaceCMYK, ColorSpaceYCCK:
		out := make([]byte, width*3)
		for i := 0; i < width; i++ {
			s := i * 4
			d := i * 3
			out[d], out[d+1], out[d+2] = cmykLikeToRGB(line[s], line[s+1], line[s+2], line[s+3], cs, invertedCMYK)
		}
		return out
	default:
		return line
	}
}

func rgbColormap(cm *Colormap, cs ColorSpace, invertedCMYK bool) *Colormap {
	if cm == nil || cm.NumColors <= 0 {
		return cm
	}
	if cs == ColorSpaceRGB {
		return cm
	}
	red := make([]uint8, cm.NumColors)
	green := make([]uint8, cm.NumColors)
	blue := make([]uint8, cm.NumColors)
	for i := 0; i < cm.NumColors; i++ {
		red[i], green[i], blue[i] = colormapEntryToRGB(cm, byte(i), cs, invertedCMYK)
	}
	return &Colormap{Maps: [][]uint8{red, green, blue}, NumColors: cm.NumColors}
}

func colormapEntryToRGB(cm *Colormap, idx byte, cs ColorSpace, invertedCMYK bool) (byte, byte, byte) {
	if cm == nil || cm.NumColors <= 0 || len(cm.Maps) == 0 {
		return 0, 0, 0
	}
	i := int(idx)
	if i >= cm.NumColors {
		i = cm.NumColors - 1
	}
	switch cs {
	case ColorSpaceGrayscale:
		if i >= len(cm.Maps[0]) {
			return 0, 0, 0
		}
		v := cm.Maps[0][i]
		return v, v, v
	case ColorSpaceRGB:
		if len(cm.Maps) < 3 || i >= len(cm.Maps[0]) || i >= len(cm.Maps[1]) || i >= len(cm.Maps[2]) {
			return 0, 0, 0
		}
		return cm.Maps[0][i], cm.Maps[1][i], cm.Maps[2][i]
	case ColorSpaceYCbCr:
		if len(cm.Maps) < 3 || i >= len(cm.Maps[0]) || i >= len(cm.Maps[1]) || i >= len(cm.Maps[2]) {
			return 0, 0, 0
		}
		return color.YCbCrToRGB(cm.Maps[0][i], cm.Maps[1][i], cm.Maps[2][i])
	case ColorSpaceBigGamutYCbCr:
		if len(cm.Maps) < 3 || i >= len(cm.Maps[0]) || i >= len(cm.Maps[1]) || i >= len(cm.Maps[2]) {
			return 0, 0, 0
		}
		return bigGamutYCbCrToRGB(cm.Maps[0][i], cm.Maps[1][i], cm.Maps[2][i])
	case ColorSpaceCMYK, ColorSpaceYCCK:
		if len(cm.Maps) < 4 || i >= len(cm.Maps[0]) || i >= len(cm.Maps[1]) || i >= len(cm.Maps[2]) || i >= len(cm.Maps[3]) {
			return 0, 0, 0
		}
		return cmykLikeToRGB(cm.Maps[0][i], cm.Maps[1][i], cm.Maps[2][i], cm.Maps[3][i], cs, invertedCMYK)
	default:
		return 0, 0, 0
	}
}

func cmykLikeToRGB(c, m, y, k byte, cs ColorSpace, invertedCMYK bool) (byte, byte, byte) {
	if cs == ColorSpaceYCCK {
		c, m, y = yccToCMY(c, m, y)
	}
	if invertedCMYK {
		return byte(int(c) * int(k) / 255), byte(int(m) * int(k) / 255), byte(int(y) * int(k) / 255)
	}
	red, green, blue, _ := color.CMYK{C: c, M: m, Y: y, K: k}.RGBA()
	return byte(red >> 8), byte(green >> 8), byte(blue >> 8)
}

func yccToCMY(y, cb, cr byte) (byte, byte, byte) {
	yy := int(y)
	cbb := int(cb)
	crr := int(cr)
	r := clamp8(yy + ((91881 * (crr - 128)) >> 16))
	g := clamp8(yy - ((22554*(cbb-128) + 46802*(crr-128)) >> 16))
	b := clamp8(yy + ((116130 * (cbb - 128)) >> 16))
	return byte(255 - r), byte(255 - g), byte(255 - b)
}

func bigGamutYCbCrToRGB(y, cb, cr byte) (byte, byte, byte) {
	yy := int(y)
	cbb := int(cb) - 128
	crr := int(cr) - 128
	r := yy + ((91882*crr + 32768) >> 15)
	g := yy - ((46720*crr + 22553*cbb + 16384) >> 15)
	b := yy + ((116130*cbb + 32768) >> 15)
	return byte(clamp8(r)), byte(clamp8(g)), byte(clamp8(b))
}

func rgbToBigGamutYCbCr(r, g, b byte) (byte, byte, byte) {
	y, cb, cr := color.RGBToYCbCr(r, g, b)
	return y, halfCenteredChroma(cb), halfCenteredChroma(cr)
}

func halfCenteredChroma(v byte) byte {
	delta := int(v) - 128
	if delta >= 0 {
		return byte(128 + (delta+1)/2)
	}
	return byte(128 - ((-delta + 1) / 2))
}
