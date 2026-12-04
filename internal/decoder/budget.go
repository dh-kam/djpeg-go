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
	if bytes <= 0 {
		return nil
	}
	if b.limit > 0 && b.used+bytes > b.limit {
		return fmt.Errorf("%w: %s needs %d bytes, used %d, limit is %d",
			ErrMemoryLimitExceeded, purpose, bytes, b.used, b.limit)
	}
	b.used += bytes
	return nil
}

// checkStream fails when an entropy stream of n bytes alone exceeds the limit.
func (b *memoryBudget) checkStream(n int) error {
	if b.limit > 0 && int64(n) > b.limit {
		return fmt.Errorf("%w: entropy stream needs at least %d bytes, limit is %d",
			ErrMemoryLimitExceeded, n, b.limit)
	}
	return nil
}
