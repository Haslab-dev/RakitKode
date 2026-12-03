// Package worktree manages isolated git worktrees for parallel agent runs
// so concurrent sub-agents do not interfere with the primary working tree.
package worktree

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Info describes an isolated git worktree provisioned for an agent session.
type Info struct {
	WorktreePath string    `json:"worktree_path"`
	BranchName   string    `json:"branch_name"`
	BaseBranch   string    `json:"base_branch"`
	SessionID    string    `json:"session_id"`
	CreatedAt    time.Time `json:"created_at"`
}

// Manager creates, inspects, and cleans up git worktrees under <repo>/.worktrees.
type Manager struct {
	repoRoot string
}

// NewManager returns a worktree manager rooted at repoRoot.
func NewManager(repoRoot string) *Manager {
	return &Manager{repoRoot: repoRoot}
}

// IsGitRepo reports whether repoRoot is inside a git repository.
func (m *Manager) IsGitRepo() bool {
	if strings.TrimSpace(m.repoRoot) == "" {
		return false
	}
	cmd := exec.Command("git", "rev-parse", "--git-dir")
	cmd.Dir = m.repoRoot
	return cmd.Run() == nil
}

// CurrentBranch returns the active branch name (or "HEAD" if detached).
func (m *Manager) CurrentBranch() (string, error) {
	out, err := m.gitOutput("rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// Create provisions an isolated worktree at <repo>/.worktrees/<sessionID>
// on a new branch agent/<sessionID> based on HEAD.
func (m *Manager) Create(sessionID string) (*Info, error) {
	if !m.IsGitRepo() {
		return nil, fmt.Errorf("not a git repository: %s", m.repoRoot)
	}
	cleanID := sanitizeID(sessionID)
	if cleanID == "" {
		return nil, fmt.Errorf("invalid session id for worktree: %q", sessionID)
	}
	baseBranch, err := m.CurrentBranch()
	if err != nil {
		return nil, err
	}

	branchName := "agent/" + cleanID
	wtPath := filepath.Join(m.repoRoot, ".worktrees", cleanID)

	if _, err := os.Stat(wtPath); err == nil {
		_ = m.Remove(cleanID, true)
		_ = os.RemoveAll(wtPath)
	}
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o755); err != nil {
		return nil, fmt.Errorf("create worktrees dir: %w", err)
	}

	if _, err := m.gitOutput("worktree", "add", "-b", branchName, wtPath, "HEAD"); err != nil {
		return nil, err
	}

	return &Info{
		WorktreePath: wtPath,
		BranchName:   branchName,
		BaseBranch:   baseBranch,
		SessionID:    cleanID,
		CreatedAt:    time.Now().UTC(),
	}, nil
}

// Remove detaches and removes the worktree for sessionID, optionally deleting its branch.
func (m *Manager) Remove(sessionID string, deleteBranch bool) error {
	cleanID := sanitizeID(sessionID)
	if cleanID == "" {
		return nil
	}
	wtPath := filepath.Join(m.repoRoot, ".worktrees", cleanID)
	_, err := m.gitOutput("worktree", "remove", "--force", wtPath)
	if err != nil {
		_ = os.RemoveAll(wtPath)
		_, _ = m.gitOutput("worktree", "prune")
	}
	if deleteBranch {
		_, _ = m.gitOutput("branch", "-D", "agent/"+cleanID)
	}
	return nil
}

func (m *Manager) gitOutput(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = m.repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func sanitizeID(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
