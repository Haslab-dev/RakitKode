package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/Haslab-dev/RakitKode/llm"
)

const (
	recentToolResultBudget = 64 * 1024
	compactionMinKeepTail  = 2
	compactionMaxKeepTail  = 4
	maxSummaryAttempts     = 2
)

const compactionSystemPrompt = `You are a helpful AI assistant tasked with summarizing conversations.

When asked to summarize, provide a detailed but concise summary of the conversation.
Focus on information that would be helpful for continuing the conversation, including:
- What was done
- What is currently being worked on
- Which files are being modified
- What needs to be done next
- Key user requests, constraints, or preferences that should persist
- Important technical decisions and why they were made

Your summary should be comprehensive enough to provide context but concise enough to be quickly understood.

Do not respond to any questions in the conversation, only output the summary.`

const compactionUserPrompt = `Provide a detailed summary for continuing our conversation above.
Focus on information that would be helpful for continuing the conversation, including what we did, what we're doing, which files we're working on, and what we're going to do next.

Stick to this template:
---
## Goal
[What goal(s) is the user trying to accomplish?]

## Instructions
- [Important instructions the user gave that are relevant]
- [If there is a plan or spec, include information about it]

## Discoveries
[Notable things learned during this conversation]

## Accomplished
[What work has been completed, what is still in progress, what is left?]

## Relevant files / directories
[Structured list of relevant files that have been read, edited, or created]

## Todo list
[If a todo list was in use, repeat it here verbatim with each item's current status; it must be kept up to date with update_tasks after continuing. Otherwise omit this section]
---`

// collapseToolResults walks backwards through messages, keeping up to
// recentBudgetBytes of the newest tool results verbatim and replacing older
// oversized tool outputs with a compact placeholder.
func collapseToolResults(msgs []AgentMessage, recentBudgetBytes int) ([]AgentMessage, bool) {
	if len(msgs) == 0 {
		return msgs, false
	}
	out := make([]AgentMessage, len(msgs))
	copy(out, msgs)

	remaining := recentBudgetBytes
	changed := false
	for i := len(out) - 1; i >= 0; i-- {
		if out[i].Role != "tool" {
			continue
		}
		blocks := make([]ContentBlock, len(out[i].Content))
		copy(blocks, out[i].Content)
		msgChanged := false
		for j := len(blocks) - 1; j >= 0; j-- {
			if blocks[j].Type != "tool_result" {
				continue
			}
			n := len(blocks[j].Text)
			if n <= remaining {
				remaining -= n
				continue
			}
			remaining = 0
			if n > 256 {
				blocks[j].Text = fmt.Sprintf("[tool result omitted (%d bytes)]", n)
				msgChanged = true
			}
		}
		if msgChanged {
			out[i].Content = blocks
			changed = true
		}
	}
	return out, changed
}

// selectCarryTail chooses the start index of the verbatim carried tail so that
// recent messages fit within budgetBytes and never split an assistant tool_call
// message from its tool_result messages. Always leaves index 0 for firstMsg.
func selectCarryTail(msgs []AgentMessage, budgetBytes int) int {
	if len(msgs) <= compactionMinKeepTail+1 {
		return 1
	}
	if budgetBytes <= 0 {
		budgetBytes = recentToolResultBudget
	}

	used := 0
	splitIdx := len(msgs) - compactionMinKeepTail
	for i := len(msgs) - 1; i >= 1; i-- {
		msgBytes := estimateAgentMessageBytes(msgs[i])
		if i < len(msgs)-compactionMinKeepTail && used+msgBytes > budgetBytes {
			break
		}
		used += msgBytes
		splitIdx = i
		if len(msgs)-splitIdx >= compactionMaxKeepTail {
			break
		}
	}

	// Advance forward if splitIdx lands on a tool message so we don't orphan
	// tool_results from their preceding assistant tool_call.
	for splitIdx < len(msgs)-1 && msgs[splitIdx].Role == "tool" {
		splitIdx++
	}
	if splitIdx < 1 {
		splitIdx = 1
	}
	return splitIdx
}

func estimateAgentMessageBytes(m AgentMessage) int {
	total := 0
	for _, b := range m.Content {
		total += len(b.Text) + len(b.Name) + len(b.ToolCallID)
	}
	return total
}

// summarizeWithLLM asks the LLM to produce a structured continuation summary
// over the compacted prefix, collapsing oversized tool outputs on overflow.
func (m *Manager) summarizeWithLLM(ctx context.Context, model string, prefix []AgentMessage) (string, error) {
	if m.llmClient == nil || len(prefix) == 0 {
		return "", fmt.Errorf("llm client unavailable")
	}

	collapsed, _ := collapseToolResults(prefix, recentToolResultBudget)
	for attempt := 0; attempt < maxSummaryAttempts; attempt++ {
		cleaned, _ := sanitizeRestoredMessages(collapsed)
		cleaned, _ = stripThinkingBlocks(cleaned)

		llmMsgs := make([]llm.LLMMessage, 0, len(cleaned)+2)
		llmMsgs = append(llmMsgs, llm.LLMMessage{Role: llm.RoleSystem, Content: compactionSystemPrompt})
		llmMsgs = append(llmMsgs, m.messagesToLLM(cleaned)...)
		llmMsgs = append(llmMsgs, llm.LLMMessage{Role: llm.RoleUser, Content: compactionUserPrompt})

		resp, err := m.llmClient.ChatWithProviderStream(ctx, "", model, llmMsgs, nil, nil, nil)
		if err != nil {
			if isContextOverflowError(err) && attempt+1 < maxSummaryAttempts {
				var didCollapse bool
				collapsed, didCollapse = collapseToolResults(collapsed, 0)
				if !didCollapse && len(collapsed) > 2 {
					collapsed = collapsed[len(collapsed)/2:]
				}
				continue
			}
			return "", err
		}
		summary := strings.TrimSpace(resp.Content)
		if summary != "" {
			return summary, nil
		}
	}
	return "", fmt.Errorf("empty compaction summary")
}
