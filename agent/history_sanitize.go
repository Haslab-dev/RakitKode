package agent

import (
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	unavailableToolResultNote = "[Tool result not available]"
	userCancelMarker          = "[Cancelled by user]"
	userCutReplyNote          = "[Response cut off by user cancel]"
)

// removeOrphanedToolResults strips tool_result blocks that do not correspond to
// a tool_call in the most recent preceding assistant message. Empty tool
// messages left behind are dropped.
func removeOrphanedToolResults(msgs []AgentMessage) ([]AgentMessage, bool) {
	if len(msgs) == 0 {
		return msgs, false
	}
	out := make([]AgentMessage, 0, len(msgs))
	changed := false
	var activeCallIDs map[string]bool

	for _, msg := range msgs {
		switch msg.Role {
		case "assistant":
			activeCallIDs = make(map[string]bool)
			for _, tc := range msg.ToolCallBlocks() {
				if tc.ToolCallID != "" {
					activeCallIDs[tc.ToolCallID] = true
				}
			}
			out = append(out, msg)
		case "tool":
			if len(activeCallIDs) == 0 {
				changed = true
				continue
			}
			kept := make([]ContentBlock, 0, len(msg.Content))
			for _, b := range msg.Content {
				if b.Type == "tool_result" {
					if activeCallIDs[b.ToolCallID] {
						kept = append(kept, b)
					} else {
						changed = true
					}
					continue
				}
				kept = append(kept, b)
			}
			if len(kept) == 0 {
				changed = true
				continue
			}
			if len(kept) != len(msg.Content) {
				msg.Content = kept
			}
			out = append(out, msg)
		default:
			// A user or system message breaks the assistant->tool_result pairing.
			activeCallIDs = nil
			out = append(out, msg)
		}
	}
	return out, changed
}

// closeDanglingToolCalls appends synthetic error tool_result blocks for any
// tool_call in the trailing assistant turn that does not yet have a tool_result.
func closeDanglingToolCalls(msgs []AgentMessage, note string) ([]AgentMessage, bool) {
	if len(msgs) == 0 {
		return msgs, false
	}

	// Find the last assistant message since the last user/system message.
	lastAssistantIdx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" || msgs[i].Role == "system" {
			break
		}
		if msgs[i].Role == "assistant" {
			lastAssistantIdx = i
			break
		}
	}
	if lastAssistantIdx == -1 {
		return msgs, false
	}

	calls := msgs[lastAssistantIdx].ToolCallBlocks()
	if len(calls) == 0 {
		return msgs, false
	}

	answered := make(map[string]bool, len(calls))
	for i := lastAssistantIdx + 1; i < len(msgs); i++ {
		if msgs[i].Role == "tool" {
			for _, tr := range msgs[i].ToolResultBlocks() {
				if tr.ToolCallID != "" {
					answered[tr.ToolCallID] = true
				}
			}
		}
	}

	var closing []ContentBlock
	for _, tc := range calls {
		if tc.ToolCallID != "" && !answered[tc.ToolCallID] {
			closing = append(closing, ContentBlock{
				Type:       "tool_result",
				ToolCallID: tc.ToolCallID,
				Name:       tc.Name,
				Text:       note,
				IsError:    true,
			})
		}
	}
	if len(closing) == 0 {
		return msgs, false
	}

	out := append(msgs, AgentMessage{
		ID:        uuid.New().String(),
		Role:      "tool",
		Content:   closing,
		Timestamp: time.Now(),
	})
	return out, true
}

// sanitizeRestoredMessages repairs orphaned tool_results and unclosed tool_calls
// on sessions loaded from disk or compacted, preventing provider HTTP 400 errors.
func sanitizeRestoredMessages(msgs []AgentMessage) ([]AgentMessage, bool) {
	cleaned, changedOrphan := removeOrphanedToolResults(msgs)
	closed, changedDangling := closeDanglingToolCalls(cleaned, unavailableToolResultNote)
	return closed, changedOrphan || changedDangling
}

// sanitizeCancelledMessages closes any dangling tool calls and annotates a
// cut-off assistant response when a turn is cancelled mid-flight.
func sanitizeCancelledMessages(msgs []AgentMessage, rollbackLen int) ([]AgentMessage, bool) {
	if len(msgs) <= rollbackLen {
		return msgs, false
	}
	out, changed := closeDanglingToolCalls(msgs, userCancelMarker)
	if len(out) > 0 {
		last := &out[len(out)-1]
		if last.Role == "assistant" && len(last.ToolCallBlocks()) == 0 {
			text := strings.TrimSpace(last.Text())
			if text != "" && !strings.Contains(text, userCutReplyNote) {
				last.setText(text + "\n\n" + userCutReplyNote)
				changed = true
			}
		}
	}
	return out, changed
}
