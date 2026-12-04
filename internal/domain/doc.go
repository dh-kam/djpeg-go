// Package domain holds the JPEG decompression vocabulary shared by every layer:
// format constants, color space and transform enums, quantization and Huffman
// table values, the zigzag order tables, component geometry and the sampling
// rules derived from them.
//
// It is the innermost layer of the architecture and imports no other package of
// this module (see internal/archtest). Parsers, entropy decoders, IDCTs, color
// converters and the decoding pipeline all depend on it, never on each other's
// copies of these definitions.
package domain
