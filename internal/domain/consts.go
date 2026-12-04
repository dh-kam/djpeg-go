package domain

// Format limits and block geometry (jpeglib.h, jmorecfg.h).
const (
	DCTSize          = 8
	DCTSize2         = 64
	NumQuantTbls     = 4
	NumHuffTbls      = 4
	NumArithTbls     = 16
	MaxCompsInScan   = 4
	MaxSampFactor    = 4
	MaxBlocksInMCU   = 10
	MaxComponents    = 10
	JPEGMaxDimension = 65500
	RGBPixelSize     = 3
)

// Sample range (8-bit samples) and the post-IDCT range-limit table layout
// (jdct.h).
const (
	MaxJSample    = 255
	CenterJSample = 128

	RangeBits   = 2
	RangeCenter = CenterJSample << RangeBits  // 512
	RangeMask   = RangeCenter*2 - 1           // 1023
	RangeSubset = RangeCenter - CenterJSample // 384
)
