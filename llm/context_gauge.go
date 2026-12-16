package llm

import (
	"encoding/json"
	"sync"
)

const charsPerToken = 4

// ContextGauge tracks the running prompt size of a session by combining the
// provider's last ground-truth input token count with a byte estimate of any
// messages appended since that measurement.
type ContextGauge struct {
	mu       sync.Mutex
	measured int
	appended int
	deferred bool
}

// NewContextGauge initializes a gauge, optionally seeded from a persisted
// prompt token measurement.
func NewContextGauge(measured int) *ContextGauge {
	if measured < 0 {
		measured = 0
	}
	return &ContextGauge{measured: measured}
}

// Size returns the current estimated total prompt tokens (measured + appended).
func (g *ContextGauge) Size() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.measured + g.appended
}

// Record updates the gauge with a ground-truth prompt token count from a
// provider response, resetting the unmeasured appended estimate to 0.
// Zero measurements (e.g. providers that omit stream usage) are ignored.
func (g *ContextGauge) Record(measured int) {
	if g == nil || measured <= 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.measured = measured
	g.appended = 0
}

// Append adds an estimate for messages appended since the last measurement.
func (g *ContextGauge) Append(messages []LLMMessage) {
	if g == nil || len(messages) == 0 {
		return
	}
	est := EstimateMessageTokens(messages)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.appended += est
}

// Reset re-anchors the gauge after compaction or transcript replacement,
// estimating the full prompt (messages + system + tools) from scratch.
func (g *ContextGauge) Reset(messages []LLMMessage, system string, tools []ToolDefinition) {
	if g == nil {
		return
	}
	est := EstimatePromptTokens(messages, system, tools)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.measured = 0
	g.appended = est
	g.deferred = false
}

// SeedIfEmpty initializes the gauge from the transcript if no measurement or
// estimate has been recorded yet (e.g. on a resumed session before its first turn).
func (g *ContextGauge) SeedIfEmpty(messages []LLMMessage, system string, tools []ToolDefinition) {
	if g == nil {
		return
	}
	g.mu.Lock()
	empty := g.measured == 0 && g.appended == 0
	g.mu.Unlock()
	if empty {
		g.Reset(messages, system, tools)
	}
}

// DeferUsed reports whether a compaction deferral was already used since the last reset.
func (g *ContextGauge) DeferUsed() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.deferred
}

// MarkDeferred records that a compaction deferral has been spent.
func (g *ContextGauge) MarkDeferred() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.deferred = true
}

// EstimateMessageTokens approximates token count for a slice of messages using
// charsPerToken (4 bytes/token).
func EstimateMessageTokens(messages []LLMMessage) int {
	bytes := 0
	for _, m := range messages {
		switch c := m.Content.(type) {
		case string:
			bytes += len(c)
		case []byte:
			bytes += len(c)
		default:
			if c != nil {
				if b, err := json.Marshal(c); err == nil {
					bytes += len(b)
				}
			}
		}
		bytes += len(m.ReasoningContent) + len(m.Name) + len(m.ToolCallID)
		for _, tc := range m.ToolCalls {
			bytes += len(tc.ID) + len(tc.Function.Name) + len(tc.Function.Arguments)
		}
	}
	if bytes == 0 {
		return 0
	}
	tokens := bytes / charsPerToken
	if tokens == 0 {
		return 1
	}
	return tokens
}

// EstimatePromptTokens approximates token count for messages + system + tool schemas.
func EstimatePromptTokens(messages []LLMMessage, system string, tools []ToolDefinition) int {
	total := EstimateMessageTokens(messages)
	total += len(system) / charsPerToken
	if len(tools) > 0 {
		if b, err := json.Marshal(tools); err == nil {
			total += len(b) / charsPerToken
		}
	}
	return total
}
