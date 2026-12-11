package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildFileIndexSkipsVendored(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"a.go", "src/b.go", "node_modules/x.js", ".git/config", ".worktrees/abc/c.go", ".rakitkode/skills/s.md"} {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files := buildFileIndex(root)
	if len(files) != 2 {
		t.Fatalf("files = %v", files)
	}
	for _, f := range files {
		if f != "a.go" && f != filepath.Join("src", "b.go") {
			t.Fatalf("unexpected file %q", f)
		}
	}
	dirs := buildDirIndex(root)
	if len(dirs) != 1 || dirs[0] != "src/" {
		t.Fatalf("expected dirs=[src/], got %v", dirs)
	}
}

func TestCompleteAtMention(t *testing.T) {
	m := New(nil, "s")
	m.atOpen = true
	m.atStart = 3
	m.atItems = []string{"src/main.go"}
	m.atSelected = 0
	m.textarea.SetValue("hi @ma")
	m.completeAtMention()
	if got := m.textarea.Value(); got != "hi @src/main.go " {
		t.Fatalf("value = %q", got)
	}
	if m.atOpen {
		t.Fatal("popup should close")
	}

	// Folder completion keeps @dir/ ready without trailing space
	m.atOpen = true
	m.atStart = 3
	m.atItems = []string{"src/"}
	m.atSelected = 0
	m.textarea.SetValue("hi @s")
	m.completeAtMention()
	if got := m.textarea.Value(); got != "hi @src/" {
		t.Fatalf("folder value = %q, want %q", got, "hi @src/")
	}
}

func TestAtMenuOverlayFitsMaximizedWindowHeight(t *testing.T) {
	m := resize(newTestModel(t), 207, 58)
	m.atOpen = true
	m.atItems = []string{"agent/", "cmd/", "llm/", "a.go", "b.go", "c.go", "d.go", "e.go"}
	m.syncLayout()
	lines := strings.Count(m.View().Content, "\n") + 1
	if lines > 58 {
		t.Fatalf("View overflowed maximized height 58: got %d lines", lines)
	}
}
