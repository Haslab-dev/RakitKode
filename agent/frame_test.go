package agent

import (
	"strings"
	"testing"
)

func TestFrameContextUpdate(t *testing.T) {
	base := &LiveFacts{
		PlanMode:       false,
		PermissionMode: "build",
		Folder:         "/repo",
		Model:          "claude-sonnet",
	}
	if got := FrameContextUpdate(base, base.Clone()); got != "" {
		t.Fatalf("expected empty update when facts unchanged, got %q", got)
	}

	next := &LiveFacts{
		PlanMode:       true,
		PermissionMode: "plan",
		Folder:         "/repo",
		Model:          "claude-opus",
	}
	upd := FrameContextUpdate(base, next)
	if !strings.Contains(upd, "<context-update>") ||
		!strings.Contains(upd, "Plan mode is now active") ||
		!strings.Contains(upd, "claude-opus") {
		t.Fatalf("unexpected context update: %q", upd)
	}
}

func TestStripThinkingBlocks(t *testing.T) {
	msgs := []AgentMessage{
		{ID: "a1", Role: "assistant", Content: []ContentBlock{
			{Type: "thinking", Text: "secret reasoning"},
			{Type: "text", Text: "final answer"},
		}},
	}
	cleaned, changed := stripThinkingBlocks(msgs)
	if !changed {
		t.Fatal("expected stripThinkingBlocks to report changed")
	}
	if len(cleaned[0].Content) != 1 || cleaned[0].Content[0].Type != "text" {
		t.Fatalf("expected only text block remaining, got %+v", cleaned[0].Content)
	}
}
