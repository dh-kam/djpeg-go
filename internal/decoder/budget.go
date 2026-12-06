package decoder

import "fmt"

// memoryBudget enforces the optional ceiling on decoder-owned buffers
// (jpeg_memory_mgr max_memory_to_use). A zero limit means unlimited.
type memoryBudget struct {
	limit int64
	used  int64
}

// reset forgets previous reservations, keeping the limit.
func (b *memoryBudget) reset() { b.used = 0 }

// reserve accounts for bytes of the named purpose or fails when the ceiling
// would be exceeded.
func (b *memoryBudget) reserve(bytes int64, purpose string) error {
	if bytes < 0 {
		return fmt.Errorf("%w: %s invalid byte count %d", ErrMemoryLimitExceeded, purpose, bytes)
	}
	if bytes == 0 {
		return nil
	}
	if b.limit > 0 && bytes > b.limit-b.used {
		return fmt.Errorf("%w: %s needs %d bytes, used %d, limit is %d",
			ErrMemoryLimitExceeded, purpose, bytes, b.used, b.limit)
	}
	b.used += bytes
	return nil
}

// release returns bytes from a previously reserved transient buffer back to the budget.
func (b *memoryBudget) release(bytes int64) {
	if bytes <= 0 {
		return
	}
	b.used -= bytes
	if b.used < 0 {
		b.used = 0
	}
}

// checkStream fails when an entropy stream of n bytes together with existing
// reservations exceeds the limit.
func (b *memoryBudget) checkStream(n int) error {
	if n < 0 {
		return fmt.Errorf("%w: invalid entropy stream size %d", ErrMemoryLimitExceeded, n)
	}
	if b.limit > 0 && int64(n) > b.limit-b.used {
		return fmt.Errorf("%w: entropy stream needs at least %d bytes, limit is %d",
			ErrMemoryLimitExceeded, n, b.limit)
	}
	return nil
}
