package agent

import (
	"fmt"
	"strings"
)

const (
	frameUpdateOpen  = "<context-update>\nThis changed since the conversation started and replaces what the system prompt says about it.\n\n"
	frameUpdateClose = "\n</context-update>"
)

// LiveFacts tracks mutable runtime facts for a session so mid-run changes
// (plan mode, permission mode, model, folder) are communicated via a trailing
// <context-update> block instead of mutating the cached system prompt prefix.
type LiveFacts struct {
	PlanMode       bool
	PermissionMode string
	Folder         string
	Model          string
}

// Clone returns a shallow copy of LiveFacts.
func (f *LiveFacts) Clone() *LiveFacts {
	if f == nil {
		return nil
	}
	cp := *f
	return &cp
}

// FrameContextUpdate compares previously told LiveFacts against current facts
// and returns a <context-update> block describing only what changed, or "" if identical.
func FrameContextUpdate(told, now *LiveFacts) string {
	if told == nil || now == nil {
		return ""
	}
	var changes []string
	if told.PlanMode != now.PlanMode {
		if now.PlanMode {
			changes = append(changes, "Plan mode is now active. Only read-only exploration and planning tools are allowed; do not edit files until plan mode ends.")
		} else {
			changes = append(changes, "Plan mode ended. You may edit files again.")
		}
	}
	if told.PermissionMode != now.PermissionMode && now.PermissionMode != "" {
		changes = append(changes, fmt.Sprintf("Permission mode changed to %q.", now.PermissionMode))
	}
	if told.Model != now.Model && now.Model != "" {
		changes = append(changes, fmt.Sprintf("Active model switched to %q.", now.Model))
	}
	if told.Folder != now.Folder && now.Folder != "" {
		changes = append(changes, fmt.Sprintf("Working directory changed to %q.", now.Folder))
	}
	if len(changes) == 0 {
		return ""
	}
	return frameUpdateOpen + strings.Join(changes, "\n") + frameUpdateClose
}

// stripThinkingBlocks removes thinking content blocks from messages when a
// provider rejects stale/unbound thinking signatures after a model or prefix switch.
func stripThinkingBlocks(msgs []AgentMessage) ([]AgentMessage, bool) {
	changed := false
	for i := range msgs {
		if len(msgs[i].Content) == 0 {
			continue
		}
		kept := make([]ContentBlock, 0, len(msgs[i].Content))
		for _, b := range msgs[i].Content {
			if b.Type == "thinking" {
				changed = true
				continue
			}
			kept = append(kept, b)
		}
		if len(kept) != len(msgs[i].Content) {
			msgs[i].Content = kept
		}
	}
	return msgs, changed
}
