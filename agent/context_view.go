package agent

import (
	"fmt"
	"strings"
)

const (
	recentGroupsKeepFull = 8
	toolResultKeepChars  = 400
)

type msgGroupKind int

const (
	groupUser msgGroupKind = iota
	groupAssistant
	groupTool
)

type msgGroup struct {
	kind     msgGroupKind
	messages []AgentMessage
	mustKeep bool
}

// buildSmartContextView constructs a non-destructive provider request view from
// canonical session messages. Tool call/result groups remain atomic, the first
// user task and recent turns are preserved verbatim, and older oversized tool
// outputs are compacted to a short preview.
func buildSmartContextView(msgs []AgentMessage, maxMessages int) ([]AgentMessage, bool) {
	if len(msgs) == 0 {
		return nil, false
	}

	groups := groupAgentMessages(msgs)
	if len(groups) == 0 {
		return nil, false
	}

	// Mark the first user group and the most recent groups as must-keep.
	for i := range groups {
		if groups[i].kind == groupUser {
			groups[i].mustKeep = true
			break
		}
	}
	keepStart := len(groups) - recentGroupsKeepFull
	if keepStart < 0 {
		keepStart = 0
	}
	for i := keepStart; i < len(groups); i++ {
		groups[i].mustKeep = true
	}

	// Compact oversized tool outputs in older (non-protected) tool groups.
	compacted := false
	for i := 0; i < keepStart; i++ {
		if groups[i].kind != groupTool {
			continue
		}
		for j := range groups[i].messages {
			msg := &groups[i].messages[j]
			if msg.Role != "tool" {
				continue
			}
			for k := range msg.Content {
				blk := &msg.Content[k]
				if blk.Type == "tool_result" && len(blk.Text) > toolResultKeepChars {
					head := blk.Text[:toolResultKeepChars]
					blk.Text = fmt.Sprintf("%s\n... [earlier tool output compacted: %d -> %d chars]", head, len(blk.Text), toolResultKeepChars)
					compacted = true
				}
			}
		}
	}

	// Flatten groups, evicting oldest non-protected groups if maxMessages > 0.
	totalMsgs := 0
	for _, g := range groups {
		totalMsgs += len(g.messages)
	}
	if maxMessages > 0 && totalMsgs > maxMessages {
		for i := range groups {
			if totalMsgs <= maxMessages {
				break
			}
			if groups[i].mustKeep {
				continue
			}
			totalMsgs -= len(groups[i].messages)
			groups[i].messages = nil
			compacted = true
		}
	}

	out := make([]AgentMessage, 0, totalMsgs)
	for _, g := range groups {
		out = append(out, g.messages...)
	}
	return out, compacted
}

// groupAgentMessages groups assistant tool_call messages with their subsequent
// tool_result messages so tool_call_id pairs are never split across compaction.
func groupAgentMessages(msgs []AgentMessage) []msgGroup {
	var groups []msgGroup
	i := 0
	for i < len(msgs) {
		m := msgs[i]
		if m.Role == "assistant" && hasToolCallBlock(m) {
			grp := msgGroup{
				kind:     groupTool,
				messages: []AgentMessage{cloneAgentMessage(m)},
			}
			i++
			for i < len(msgs) && msgs[i].Role == "tool" {
				grp.messages = append(grp.messages, cloneAgentMessage(msgs[i]))
				i++
			}
			groups = append(groups, grp)
			continue
		}
		kind := groupAssistant
		if m.Role == "user" {
			kind = groupUser
		}
		groups = append(groups, msgGroup{
			kind:     kind,
			messages: []AgentMessage{cloneAgentMessage(m)},
		})
		i++
	}
	return groups
}

func hasToolCallBlock(m AgentMessage) bool {
	for _, b := range m.Content {
		if b.Type == "tool_call" {
			return true
		}
	}
	return false
}

func cloneAgentMessage(m AgentMessage) AgentMessage {
	cp := m
	if len(m.Content) > 0 {
		cp.Content = make([]ContentBlock, len(m.Content))
		copy(cp.Content, m.Content)
	}
	return cp
}

// formatContextCompactionNote returns a concise harness note when older groups
// were compacted or evicted from the provider view.
func formatContextCompactionNote(compacted bool) string {
	if !compacted {
		return ""
	}
	return strings.TrimSpace("(Note: older tool outputs or turns were compacted in this request view; canonical session history remains intact.)")
}
