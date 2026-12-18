package services

import (
	"errors"
	"sync"
)

// WaitGroup is like [sync.WaitGroup], but [WaitGroup.TryAdd] may be called after [WaitGroup.Wait]
// and will return an error rather than cause a race.
// This is useful for situations where you want to wait for ongoing operations while blocking any new operations, like a Close() method.
type WaitGroup struct {
	mu      sync.Mutex
	cond    sync.Cond
	count   int
	waiting bool
}

func (t *WaitGroup) ensureCond() { t.cond.L = &t.mu }

// TryAdd increments the internal count by n, or returns an error if [WaitGroup.Wait] has already been called.
// If successful, [WaitGroup.Done] must be called n times when complete.
func (t *WaitGroup) TryAdd(n int) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.waiting {
		return errors.New("stopped")
	}
	t.count += n

	return nil
}

// Done decrements the internal count.
func (t *WaitGroup) Done() {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.count--
	if t.count == 0 {
		t.ensureCond()
		t.cond.Signal()
	}
}

// Wait halts future [WaitGroup.TryAdd] calls and then blocks until all [WaitGroup.Done] calls complete.
func (t *WaitGroup) Wait() {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.waiting = true
	if t.count != 0 {
		t.ensureCond()
		t.cond.Wait()
	}
}
