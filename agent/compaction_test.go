package agent

import (
	"strings"
	"testing"
)

func TestCollapseToolResults(t *testing.T) {
	bigOld := strings.Repeat("x", 2048)
	recentSmall := strings.Repeat("y", 512)

	msgs := []AgentMessage{
		{ID: "u1", Role: "user", Content: []ContentBlock{{Type: "text", Text: "go"}}},
		{ID: "t1", Role: "tool", Content: []ContentBlock{{Type: "tool_result", ToolCallID: "c1", Name: "read", Text: bigOld}}},
		{ID: "t2", Role: "tool", Content: []ContentBlock{{Type: "tool_result", ToolCallID: "c2", Name: "read", Text: recentSmall}}},
	}

	collapsed, changed := collapseToolResults(msgs, 1024)
	if !changed {
		t.Fatal("expected older oversized tool result to be collapsed")
	}
	if !strings.Contains(collapsed[1].Content[0].Text, "tool result omitted (2048 bytes)") {
		t.Fatalf("expected omitted placeholder for old tool result, got %q", collapsed[1].Content[0].Text)
	}
	if collapsed[2].Content[0].Text != recentSmall {
		t.Fatalf("expected newest tool result within budget to stay verbatim")
	}
}

func TestSelectCarryTailRespectsAssistantToolBoundary(t *testing.T) {
	msgs := []AgentMessage{
		{ID: "u1", Role: "user", Content: []ContentBlock{{Type: "text", Text: "first"}}},
		{ID: "a1", Role: "assistant", Content: []ContentBlock{{Type: "text", Text: strings.Repeat("a", 500)}}},
		{ID: "u2", Role: "user", Content: []ContentBlock{{Type: "text", Text: "next"}}},
		{ID: "a2", Role: "assistant", Content: []ContentBlock{{Type: "tool_call", ToolCallID: "c1", Name: "read"}}},
		{ID: "t2", Role: "tool", Content: []ContentBlock{{Type: "tool_result", ToolCallID: "c1", Name: "read", Text: strings.Repeat("b", 5000)}}},
		{ID: "a3", Role: "assistant", Content: []ContentBlock{{Type: "text", Text: "done"}}},
	}

	splitIdx := selectCarryTail(msgs, 1000)
	if splitIdx < 1 || splitIdx >= len(msgs) {
		t.Fatalf("invalid splitIdx %d", splitIdx)
	}
	if msgs[splitIdx].Role == "tool" {
		t.Fatalf("splitIdx %d must not start on an orphaned tool message", splitIdx)
	}
}
