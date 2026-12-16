package tools

import (
	"errors"
	"sync"
	"time"
)

var ErrDeadlineExceeded = errors.New("timeout exceeded")

// Deadline tracks a tool call's remaining execution budget. Waiting on user
// interaction (such as a permission prompt) does not count against the budget
// when wrapped in PausedWhile.
type Deadline struct {
	mu    sync.Mutex
	hasAt bool
	at    time.Time
}

// NewDeadline creates a Deadline expiring after budget. A non-positive budget
// produces an unbounded deadline unless zero is explicitly passed to NewDeadlineAt.
func NewDeadline(budget time.Duration) *Deadline {
	return &Deadline{
		hasAt: true,
		at:    time.Now().Add(budget),
	}
}

// PausedWhile runs fn and shifts the deadline forward by the elapsed wait time.
func (d *Deadline) PausedWhile(fn func()) {
	start := time.Now()
	fn()
	if d == nil {
		return
	}
	elapsed := time.Since(start)
	d.mu.Lock()
	if d.hasAt {
		d.at = d.at.Add(elapsed)
	}
	d.mu.Unlock()
}

// Remaining returns the time left until deadline, or (0, false) if unbounded.
func (d *Deadline) Remaining() (time.Duration, bool) {
	if d == nil {
		return 0, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.hasAt {
		return 0, false
	}
	rem := time.Until(d.at)
	if rem < 0 {
		rem = 0
	}
	return rem, true
}

// Check returns ErrDeadlineExceeded if the deadline has expired.
func (d *Deadline) Check() error {
	rem, bounded := d.Remaining()
	if bounded && rem == 0 {
		return ErrDeadlineExceeded
	}
	return nil
}

// CapTimeout clamps requested to the remaining deadline budget, or returns
// ErrDeadlineExceeded if the deadline has already expired.
func (d *Deadline) CapTimeout(requested time.Duration) (time.Duration, error) {
	rem, bounded := d.Remaining()
	if !bounded {
		return requested, nil
	}
	if rem == 0 {
		return 0, ErrDeadlineExceeded
	}
	if requested > rem {
		return rem, nil
	}
	return requested, nil
}
