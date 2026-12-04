package entropy

import (
	"github.com/dh-kam/djpeg-go/internal/domain"
	"testing"
)

func TestBlockType(t *testing.T) {
	// Verify domain.Block is 64 elements
	var b domain.Block
	if len(b) != domain.DCTSize2 {
		t.Errorf("Block length = %d, want %d", len(b), domain.DCTSize2)
	}

	// Verify zero-initialized
	for i, v := range b {
		if v != 0 {
			t.Errorf("Block[%d] = %d, want 0", i, v)
		}
	}
}

func TestHuffmanTableType(t *testing.T) {
	ht := &domain.HuffTable{}
	if len(ht.Bits) != 17 {
		t.Errorf("Bits length = %d, want 17", len(ht.Bits))
	}
	if len(ht.HuffVal) != 256 {
		t.Errorf("HuffVal length = %d, want 256", len(ht.HuffVal))
	}
	if ht.SentTable {
		t.Error("SentTable should be false by default")
	}
}

func TestDerivedHuffTableType(t *testing.T) {
	var dt DerivedHuffTable
	if len(dt.MaxCode) != 18 {
		t.Errorf("MaxCode length = %d, want 18", len(dt.MaxCode))
	}
	if len(dt.ValOffset) != 17 {
		t.Errorf("ValOffset length = %d, want 17", len(dt.ValOffset))
	}
	if len(dt.LookNBits) != (1 << HuffLookahead) {
		t.Errorf("LookNBits length = %d, want %d", len(dt.LookNBits), 1<<HuffLookahead)
	}
	if len(dt.LookSym) != (1 << HuffLookahead) {
		t.Errorf("LookSym length = %d, want %d", len(dt.LookSym), 1<<HuffLookahead)
	}
}

func TestBitReadWorkingStateType(t *testing.T) {
	var s BitReadWorkingState
	if s.BytesInBuffer != 0 {
		t.Error("BytesInBuffer should be 0 by default")
	}
	if s.GetBuffer != 0 {
		t.Error("GetBuffer should be 0 by default")
	}
	if s.BitsLeft != 0 {
		t.Error("BitsLeft should be 0 by default")
	}
}

func TestSavableStateType(t *testing.T) {
	var s SavableState
	if s.EOBRUN != 0 {
		t.Error("EOBRUN should be 0 by default")
	}
	for i, v := range s.LastDCVal {
		if v != 0 {
			t.Errorf("LastDCVal[%d] = %d, want 0", i, v)
		}
	}
}

func TestNaturalOrderLength(t *testing.T) {
	// domain.NaturalOrder should have at least 80 entries (64 + 16 guard)
	if len(domain.NaturalOrder) < 80 {
		t.Errorf("NaturalOrder length = %d, want >= 80", len(domain.NaturalOrder))
	}
	// First entry should be 0 (DC coefficient)
	if domain.NaturalOrder[0] != 0 {
		t.Errorf("NaturalOrder[0] = %d, want 0", domain.NaturalOrder[0])
	}
	// Last valid entry should be 63
	if domain.NaturalOrder[63] != 63 {
		t.Errorf("NaturalOrder[63] = %d, want 63", domain.NaturalOrder[63])
	}
	// Guard entries should be 63
	for i := 64; i < 80; i++ {
		if domain.NaturalOrder[i] != 63 {
			t.Errorf("NaturalOrder[%d] = %d, want 63 (guard)", i, domain.NaturalOrder[i])
		}
	}
}

func TestConstants(t *testing.T) {
	if domain.DCTSize != 8 {
		t.Errorf("DCTSize = %d, want 8", domain.DCTSize)
	}
	if domain.DCTSize2 != 64 {
		t.Errorf("DCTSize2 = %d, want 64", domain.DCTSize2)
	}
	if domain.RangeCenter != 512 {
		t.Errorf("RangeCenter = %d, want 512", domain.RangeCenter)
	}
	if domain.RangeMask != 1023 {
		t.Errorf("RangeMask = %d, want 1023", domain.RangeMask)
	}
	if domain.MaxJSample != 255 {
		t.Errorf("MaxJSample = %d, want 255", domain.MaxJSample)
	}
	if HuffLookahead != 8 {
		t.Errorf("HuffLookahead = %d, want 8", HuffLookahead)
	}
	if BitBufSize != 32 {
		t.Errorf("BitBufSize = %d, want 32", BitBufSize)
	}
}
