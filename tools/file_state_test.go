package tools

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileStateTrackerDigestAllowsSameContentMtimeBump(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(p, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tracker := NewFileStateTracker()
	tracker.MarkRead(p)

	// Rewrite identical content with a newer mtime (e.g. formatter/git hook).
	if err := os.WriteFile(p, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(5 * time.Second)
	_ = os.Chtimes(p, future, future)

	if err := tracker.CheckFresh(p); err != nil {
		t.Fatalf("expected identical content with bumped mtime to pass CheckFresh, got: %v", err)
	}

	// Now change actual content -> must fail CheckFresh.
	if err := os.WriteFile(p, []byte("package other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tracker.CheckFresh(p); err == nil {
		t.Fatal("expected modified content to fail CheckFresh")
	}
}

func TestFileStateTrackerLock(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "locked.txt")
	tracker := NewFileStateTracker()
	unlock := tracker.AcquireFileLock(p)
	unlock()
}
