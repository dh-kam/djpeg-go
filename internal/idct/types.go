package idct

import "github.com/dh-kam/djpeg-go/internal/domain"

// ISlowMultTable is the multiplier table for the accurate integer IDCT.
type ISlowMultTable [domain.DCTSize2]int32

// IFASTMultTable is the multiplier table for the fast integer IDCT.
type IFASTMultTable [domain.DCTSize2]int32

// FloatMultTable is the multiplier table for the floating-point IDCT.
type FloatMultTable [domain.DCTSize2]float64

// RangeLimitTable provides the range-limiting lookup table for post-IDCT
// sample clamping and level shifting.
//
// This matches IJG's IDCT_range_limit(cinfo) pointer, which is
// sample_range_limit - RANGE_SUBSET, where RANGE_SUBSET = RANGE_CENTER - CENTERJSAMPLE.
//
// The IDCT adds RANGE_CENTER to the descaled result, then indexes this table
// with (value & RANGE_MASK). The table converts from level-shifted values
// to the final unsigned output:
//
//	Index   0..383   : value 0    (for signed values < -128, clamp to black)
//	Index 384..639   : value 0..255 (identity for signed values -128..127)
//	Index 640..1023  : value 255  (for signed values > 127, clamp to white)
//
// Entries 1024..1279 are a copy of 0..255 for safety.
type RangeLimitTable [5 * 256]domain.JSAMPLE

// globalRangeLimitTable is a package-level singleton range-limit table,
// initialized once and reused by all decoders. This avoids allocating
// 1280 bytes (5*256) per decoder instance.
var globalRangeLimitTable *RangeLimitTable

func init() {
	var t RangeLimitTable

	// Index 0..383: clamp to 0 (negative values)
	for i := 0; i < domain.RangeSubset; i++ {
		t[i] = 0
	}

	// Index 384..639: identity mapping (0..255)
	for i := 0; i <= domain.MaxJSample; i++ {
		t[domain.RangeSubset+i] = domain.JSAMPLE(i)
	}

	// Index 640..1023: clamp to 255 (positive overflow)
	for i := domain.RangeSubset + domain.MaxJSample + 1; i <= domain.RangeMask; i++ {
		t[i] = domain.MaxJSample
	}

	// Entries 1024..1279: simple 0..255 copy (safety/fallback)
	for i := 0; i < 256; i++ {
		t[1024+i] = domain.JSAMPLE(i)
	}

	globalRangeLimitTable = &t
}

// NewRangeLimitTable creates and initializes the range-limit table.
// This matches IJG's IDCT_range_limit pointer layout exactly.
// Returns a pointer to a shared singleton; do not modify the returned table.
func NewRangeLimitTable() *RangeLimitTable {
	return globalRangeLimitTable
}
