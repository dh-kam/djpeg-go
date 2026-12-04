package domain

// JCOEF is the type of a quantized or dequantized DCT coefficient.
type JCOEF = int16

// JSAMPLE is an 8-bit image sample.
type JSAMPLE = uint8

// JOCTET is a byte of the compressed data stream.
type JOCTET = byte

// Block is one 8x8 block of DCT coefficients (natural order after decoding).
type Block [DCTSize2]JCOEF

// BlockRow is one row of output samples.
type BlockRow []JSAMPLE
