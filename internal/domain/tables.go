package domain

// QuantTable is a quantization table: 64 values in natural (row-major) order.
type QuantTable struct {
	QuantVal  [DCTSize2]uint16
	SentTable bool
}

// HuffTable is a Huffman table definition as it appears in a DHT segment.
type HuffTable struct {
	Bits      [17]uint8 // Bits[k] = # of symbols with code length k; Bits[0] unused
	HuffVal   [256]uint8
	SentTable bool
}

// JDivRoundUp computes a/b rounded up to the next integer (b > 0, a >= 0).
func JDivRoundUp(a, b int) int {
	if a <= 0 || b <= 0 {
		return 0
	}
	return (a-1)/b + 1
}
