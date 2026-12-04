package decoder

import (
	"errors"
	"testing"
)

func TestMemoryBudgetUnlimited(t *testing.T) {
	var b memoryBudget
	if err := b.reserve(1<<40, "huge"); err != nil {
		t.Fatal(err)
	}
	if err := b.checkStream(1 << 30); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryBudgetLimit(t *testing.T) {
	b := memoryBudget{limit: 100}
	if err := b.reserve(60, "a"); err != nil {
		t.Fatal(err)
	}
	err := b.reserve(41, "b")
	if !errors.Is(err, ErrMemoryLimitExceeded) {
		t.Fatalf("err = %v", err)
	}
	if err := b.reserve(40, "c"); err != nil {
		t.Fatalf("exactly at the limit must succeed: %v", err)
	}
	b.reset()
	if err := b.reserve(100, "d"); err != nil {
		t.Fatalf("reset must free the budget: %v", err)
	}
	if err := b.reserve(0, "zero"); err != nil || b.reserve(-5, "neg") != nil {
		t.Fatal("non-positive reservations are free")
	}
}

func TestMemoryBudgetStreamCheck(t *testing.T) {
	b := memoryBudget{limit: 10}
	if err := b.checkStream(10); err != nil {
		t.Fatal(err)
	}
	if err := b.checkStream(11); !errors.Is(err, ErrMemoryLimitExceeded) {
		t.Fatalf("err = %v", err)
	}
}
