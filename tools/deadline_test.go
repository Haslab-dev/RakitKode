package tools

import (
	"errors"
	"testing"
	"time"
)

func TestDeadlinePausedWhileAndCap(t *testing.T) {
	d := NewDeadline(100 * time.Millisecond)
	d.PausedWhile(func() {
		time.Sleep(30 * time.Millisecond)
	})

	capped, err := d.CapTimeout(5 * time.Second)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if capped > 150*time.Millisecond || capped <= 0 {
		t.Fatalf("unexpected capped timeout: %s", capped)
	}

	expired := NewDeadline(0)
	if _, err := expired.CapTimeout(time.Second); !errors.Is(err, ErrDeadlineExceeded) {
		t.Fatalf("expected ErrDeadlineExceeded, got %v", err)
	}
}
