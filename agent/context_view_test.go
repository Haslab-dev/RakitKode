package agent

import (
	"strings"
	"testing"
)

func TestBuildSmartContextViewPreservesToolGroupsAndCompactsOldOutputs(t *testing.T) {
	msgs := []AgentMessage{
		{ID: "u1", Role: "user", Content: []ContentBlock{{Type: "text", Text: "Initial goal"}}},
		{ID: "a1", Role: "assistant", Content: []ContentBlock{{Type: "tool_call", ToolCallID: "tc1", Name: "read_file"}}},
		{ID: "t1", Role: "tool", Content: []ContentBlock{{Type: "tool_result", ToolCallID: "tc1", Text: strings.Repeat("x", 1000)}}},
	}
	for i := 0; i < recentGroupsKeepFull+2; i++ {
		msgs = append(msgs, AgentMessage{ID: "u", Role: "user", Content: []ContentBlock{{Type: "text", Text: "next"}}})
	}

	view, compacted := buildSmartContextView(msgs, 0)
	if !compacted {
		t.Fatal("expected old tool output to be compacted")
	}
	if view[0].Content[0].Text != "Initial goal" {
		t.Fatalf("expected initial user message to be preserved")
	}
	if len(view[2].Content[0].Text) >= 1000 {
		t.Fatalf("expected old tool result to be shortened, got %d chars", len(view[2].Content[0].Text))
	}
	if len(msgs[2].Content[0].Text) != 1000 {
		t.Fatalf("canonical session message must not be mutated")
	}
}
