package agent

import (
	"strings"
	"testing"

	"github.com/Haslab-dev/RakitKode/llm"
)

func TestSanitizeRestoredMessages(t *testing.T) {
	t.Run("removes orphaned tool results and closes dangling tool calls", func(t *testing.T) {
		msgs := []AgentMessage{
			{ID: "u1", Role: "user", Content: []ContentBlock{{Type: "text", Text: "hello"}}},
			// Orphaned tool result with no preceding assistant tool_call
			{ID: "t0", Role: "tool", Content: []ContentBlock{{Type: "tool_result", ToolCallID: "orphan-1", Name: "read", Text: "stale"}}},
			{ID: "a1", Role: "assistant", Content: []ContentBlock{
				{Type: "tool_call", ToolCallID: "call-1", Name: "read", Arguments: map[string]any{"path": "a.go"}},
				{Type: "tool_call", ToolCallID: "call-2", Name: "read", Arguments: map[string]any{"path": "b.go"}},
			}},
			// Partial tool result: call-1 answered, orphan-2 stripped, call-2 still dangling
			{ID: "t1", Role: "tool", Content: []ContentBlock{
				{Type: "tool_result", ToolCallID: "call-1", Name: "read", Text: "ok"},
				{Type: "tool_result", ToolCallID: "orphan-2", Name: "read", Text: "bogus"},
			}},
		}

		cleaned, changed := sanitizeRestoredMessages(msgs)
		if !changed {
			t.Fatal("expected sanitizeRestoredMessages to report changes")
		}
		// t0 should be dropped, t1 should only have call-1, and a closing tool msg should exist for call-2.
		if len(cleaned) != 4 {
			t.Fatalf("expected 4 messages after sanitization, got %d", len(cleaned))
		}
		if cleaned[2].Role != "tool" || len(cleaned[2].Content) != 1 || cleaned[2].Content[0].ToolCallID != "call-1" {
			t.Fatalf("unexpected cleaned[2]: %+v", cleaned[2])
		}
		if cleaned[3].Role != "tool" || len(cleaned[3].Content) != 1 || cleaned[3].Content[0].ToolCallID != "call-2" || !cleaned[3].Content[0].IsError {
			t.Fatalf("expected closing error tool_result for call-2, got %+v", cleaned[3])
		}
		if cleaned[3].Content[0].Text != unavailableToolResultNote {
			t.Fatalf("unexpected closing note: %q", cleaned[3].Content[0].Text)
		}
	})

	t.Run("noop on valid history", func(t *testing.T) {
		msgs := []AgentMessage{
			{ID: "u1", Role: "user", Content: []ContentBlock{{Type: "text", Text: "hi"}}},
			{ID: "a1", Role: "assistant", Content: []ContentBlock{{Type: "text", Text: "hello"}}},
		}
		cleaned, changed := sanitizeRestoredMessages(msgs)
		if changed || len(cleaned) != 2 {
			t.Fatalf("expected noop, changed=%v len=%d", changed, len(cleaned))
		}
	})
}

func TestSanitizeCancelledMessages(t *testing.T) {
	t.Run("closes dangling tool calls with cancel marker", func(t *testing.T) {
		msgs := []AgentMessage{
			{ID: "u1", Role: "user", Content: []ContentBlock{{Type: "text", Text: "run"}}},
			{ID: "a1", Role: "assistant", Content: []ContentBlock{
				{Type: "tool_call", ToolCallID: "c1", Name: "bash", Arguments: map[string]any{"command": "sleep 10"}},
			}},
		}
		cleaned, changed := sanitizeCancelledMessages(msgs, 1)
		if !changed || len(cleaned) != 3 {
			t.Fatalf("expected dangling call closed, changed=%v len=%d", changed, len(cleaned))
		}
		if cleaned[2].Content[0].Text != userCancelMarker || !cleaned[2].Content[0].IsError {
			t.Fatalf("unexpected cancel result: %+v", cleaned[2].Content[0])
		}
	})

	t.Run("annotates cut-off assistant text", func(t *testing.T) {
		msgs := []AgentMessage{
			{ID: "u1", Role: "user", Content: []ContentBlock{{Type: "text", Text: "explain"}}},
			{ID: "a1", Role: "assistant", Content: []ContentBlock{{Type: "text", Text: "Here is part 1"}}},
		}
		cleaned, changed := sanitizeCancelledMessages(msgs, 1)
		if !changed || !strings.Contains(cleaned[1].Text(), userCutReplyNote) {
			t.Fatalf("expected cut-off annotation, got %q", cleaned[1].Text())
		}
	})
}

func TestAddToolCallMalformedJSON(t *testing.T) {
	var msg AgentMessage
	msg.addToolCall(&llm.ToolCall{
		ID: "tc1",
		Function: llm.ToolFunction{
			Name:      "edit",
			Arguments: `{"path": "a.go", "old": `,
		},
	})
	if len(msg.Content) != 1 {
		t.Fatalf("expected 1 content block, got %d", len(msg.Content))
	}
	if msg.Content[0].ArgError == "" {
		t.Fatal("expected ArgError to be populated for malformed JSON arguments")
	}
}
