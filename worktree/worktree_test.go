package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}
	run("init")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "init")
	return dir
}

func TestWorktreeCreateAndRemove(t *testing.T) {
	repo := initTestRepo(t)
	mgr := NewManager(repo)
	if !mgr.IsGitRepo() {
		t.Fatal("expected IsGitRepo to be true")
	}

	info, err := mgr.Create("sub-123")
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if info.BranchName != "agent/sub-123" {
		t.Fatalf("unexpected branch: %s", info.BranchName)
	}
	if _, err := os.Stat(filepath.Join(info.WorktreePath, "README.md")); err != nil {
		t.Fatalf("expected README.md in worktree: %v", err)
	}

	if err := mgr.Remove("sub-123", true); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	if _, err := os.Stat(info.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("expected worktree path to be removed")
	}
}
