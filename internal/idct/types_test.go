package idct

import (
	"github.com/dh-kam/djpeg-go/internal/domain"
	"testing"
)

func TestNewRangeLimitTable(t *testing.T) {
	tbl := NewRangeLimitTable()
	if tbl == nil {
		t.Fatal("NewRangeLimitTable returned nil")
	}

	// domain.RangeSubset = 384, domain.RangeCenter = 512, domain.RangeMask = 1023

	// Index 0..383: clamp to 0
	if tbl[0] != 0 {
		t.Errorf("tbl[0] = %d, want 0", tbl[0])
	}
	if tbl[383] != 0 {
		t.Errorf("tbl[383] = %d, want 0", tbl[383])
	}

	// Index 384..639: identity mapping (0..255)
	if tbl[384] != 0 {
		t.Errorf("tbl[384] = %d, want 0", tbl[384])
	}
	if tbl[512] != 128 {
		t.Errorf("tbl[512] = %d, want 128", tbl[512])
	}
	if tbl[639] != 255 {
		t.Errorf("tbl[639] = %d, want 255", tbl[639])
	}

	// Index 640..1023: clamp to 255
	if tbl[640] != 255 {
		t.Errorf("tbl[640] = %d, want 255", tbl[640])
	}
	if tbl[1023] != 255 {
		t.Errorf("tbl[1023] = %d, want 255", tbl[1023])
	}

	// Safety entries 1024..1279: 0..255
	if tbl[1024] != 0 {
		t.Errorf("tbl[1024] = %d, want 0", tbl[1024])
	}
	if tbl[1279] != 255 {
		t.Errorf("tbl[1279] = %d, want 255", tbl[1279])
	}
}

func TestNewRangeLimitTableGradient(t *testing.T) {
	tbl := NewRangeLimitTable()

	// Index 384..639: identity mapping (0..255)
	for i := 0; i <= 255; i++ {
		idx := domain.RangeSubset + i // 384 + i
		want := domain.JSAMPLE(i)
		if tbl[idx] != want {
			t.Errorf("tbl[%d] = %d, want %d", idx, tbl[idx], want)
		}
	}

	// Safety entries 1024..1279: identity mapping (0..255)
	for i := 0; i <= 255; i++ {
		want := domain.JSAMPLE(i)
		if tbl[1024+i] != want {
			t.Errorf("tbl[%d] = %d, want %d", 1024+i, tbl[1024+i], want)
		}
	}
}

func TestRangeLimitTableWrapping(t *testing.T) {
	tbl := NewRangeLimitTable()

	// The IDCT uses: value & domain.RangeMask (1023)
	// domain.RangeSubset=384, domain.RangeCenter=512

	// A value of 512 (domain.RangeCenter) should map to 128
	if tbl[512&domain.RangeMask] != 128 {
		t.Errorf("tbl[512 & 1023] = %d, want 128", tbl[512&domain.RangeMask])
	}

	// A large positive value like 700: 700 & 1023 = 700 -> tbl[700] = 255 (clamp)
	if tbl[700&domain.RangeMask] != 255 {
		t.Errorf("tbl[700 & 1023] = %d, want 255", tbl[700&domain.RangeMask])
	}

	// A value of 384 should map to 0
	if tbl[384] != 0 {
		t.Errorf("tbl[384] = %d, want 0", tbl[384])
	}

	// A value of 639 should map to 255
	if tbl[639] != 255 {
		t.Errorf("tbl[639] = %d, want 255", tbl[639])
	}
}
