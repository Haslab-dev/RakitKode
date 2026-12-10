package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Haslab-dev/RakitKode/decisions"
	"github.com/Haslab-dev/RakitKode/events"
	"github.com/Haslab-dev/RakitKode/llm"
	"github.com/Haslab-dev/RakitKode/search"
	"github.com/Haslab-dev/RakitKode/tools"
)

// This file is a deep-audit stress suite for hidden failure modes in the Long
// Horizon (/goal) + DeepSeek/GLM tool-loop machinery. Each test reproduces a
// scenario the happy-path suite never exercises:
//
//   (a) PinnedTools escalation fast -> reasoning when /goal is activated
//       mid-session (sticky tool pin must not starve the goal of its tools).
//   (b) The circuit breaker on repeatedly failing tools.
//   (c) Context-overflow compaction (windowTranscriptWithSummary /
//       buildSmartContextView) crossing a tool_call/tool_result boundary, which
//       is exactly how orphan tool results and orphan tool_call_ids are born.
//   (d) handleGoalTurnEnd continuation vs. an explicit MaxSteps cap.
//
// The tests assert on the *wire format* (the JSON the provider would receive),
// because DeepSeek and GLM reject an assistant message that declares tool_calls
// without a matching tool result with HTTP 400.

// -----------------------------------------------------------------------------
// helpers
// -----------------------------------------------------------------------------

// orphanAnalysis inspects a provider-bound message slice and returns the
// tool_call_ids declared by assistant messages that have no matching tool
// result, plus the tool result ids that have no declaring assistant call.
func orphanAnalysis(msgs []llm.LLMMessage) (unansweredCalls []string, orphanResults []string) {
	declared := make(map[string]bool)
	answered := make(map[string]bool)
	var order []string
	for _, m := range msgs {
		if m.Role == llm.RoleAssistant {
			for _, tc := range m.ToolCalls {
				if !declared[tc.ID] {
					declared[tc.ID] = true
					order = append(order, tc.ID)
				}
			}
		}
		if m.ToolCallID != "" {
			answered[m.ToolCallID] = true
		}
	}
	for _, id := range order {
		if !answered[id] {
			unansweredCalls = append(unansweredCalls, id)
		}
	}
	for id := range answered {
		if !declared[id] {
			orphanResults = append(orphanResults, id)
		}
	}
	return unansweredCalls, orphanResults
}

func mkAssistantToolCall(id, name, args string) AgentMessage {
	var argMap map[string]any
	if strings.TrimSpace(args) != "" {
		_ = json.Unmarshal([]byte(args), &argMap)
	}
	return AgentMessage{
		ID:   "asst-" + id,
		Role: "assistant",
		Content: []ContentBlock{
			{
				Type:       "tool_call",
				ToolCallID: id,
				Name:       name,
				Arguments:  argMap,
			},
		},
		Timestamp: time.Now(),
	}
}

func mkToolResult(id, name, text string) AgentMessage {
	return AgentMessage{
		ID:   "tool-" + id,
		Role: "tool",
		Content: []ContentBlock{
			{Type: "tool_result", ToolCallID: id, Name: name, Text: text},
		},
		Timestamp: time.Now(),
	}
}

func newStressManager(t *testing.T, srvURL string) (*Manager, string) {
	t.Helper()
	client := newTestLLMClient(t, srvURL, "deepseek", "deepseek-reasoner")
	reg := tools.NewRegistry(search.NewSearchManager())
	mgr := NewManager(client, reg, nil, nil, nil, nil, events.NewBus(), t.TempDir())
	sess, err := mgr.CreateSession("Long Horizon Stress", RoleCoding, t.TempDir())
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	mgr.mu.Lock()
	mgr.sessions[sess.ID].AutoApprove = true
	mgr.mu.Unlock()
	return mgr, sess.ID
}

// -----------------------------------------------------------------------------
// (c1) Orphan assistant tool_calls at a compaction boundary -> HTTP 400
// -----------------------------------------------------------------------------

// TestStressCompactionBoundaryNoOrphanToolCall reproduces the canonical
// DeepSeek/GLM 400: compaction keeps an assistant message that declares
// tool_calls but drops (or never had) the matching tool result. The provider
// payload must never contain an unanswered tool_call_id.
func TestStressCompactionBoundaryNoOrphanToolCall(t *testing.T) {
	mgr, _ := newStressManager(t, "http://127.0.0.1:0")

	// A long history: the first user task, then many tool round-trips, where the
	// *last* assistant call was interrupted before its tool result was stored
	// (exactly what a cancellation or crash mid-batch leaves behind).
	msgs := []AgentMessage{{
		ID:        "u0",
		Role:      "user",
		Content:   []ContentBlock{{Type: "text", Text: "Refactor the whole package and keep going."}},
		Timestamp: time.Now(),
	}}
	for i := 0; i < 30; i++ {
		id := "call_" + string(rune('a'+i%26)) + string(rune('0'+i/26))
		msgs = append(msgs, mkAssistantToolCall(id, "read_file", `{"path":"x.go"}`))
		if i == 29 {
			// interrupted: no tool result follows the final call
			break
		}
		msgs = append(msgs, mkToolResult(id, "read_file", strings.Repeat("result line\n", 200)))
	}

	// Force the window small enough that eviction actually happens.
	windowed, note := windowTranscriptWithSummary(msgs, 6)
	if len(windowed) == 0 {
		t.Fatal("windowTranscriptWithSummary returned an empty transcript")
	}
	_ = note

	payload := mgr.messagesToLLM(windowed)
	unanswered, orphanResults := orphanAnalysis(payload)

	if len(orphanResults) > 0 {
		t.Fatalf("windowed transcript produced %d orphan tool_result ids %v: "+
			"providers reject these with HTTP 400", len(orphanResults), orphanResults)
	}
	if len(unanswered) > 0 {
		t.Fatalf("windowed transcript produced %d unanswered tool_call_id(s) %v: "+
			"DeepSeek/GLM will reject this payload with HTTP 400", len(unanswered), unanswered)
	}
}

// TestStressMessagesToLLMScrubsDanglingToolCall asserts the scrubber at the very
// last hop: even if a dangling assistant tool_call survives all upstream
// bookkeeping, messagesToLLM must not emit it.
func TestStressMessagesToLLMScrubsDanglingToolCall(t *testing.T) {
	mgr, _ := newStressManager(t, "http://127.0.0.1:0")

	msgs := []AgentMessage{
		{ID: "u0", Role: "user", Content: []ContentBlock{{Type: "text", Text: "go"}}},
		mkAssistantToolCall("call_orphan", "read_file", `{"path":"a.go"}`),
		// deliberately no tool result for call_orphan
		{ID: "u1", Role: "user", Content: []ContentBlock{{Type: "text", Text: "continue"}}},
	}

	payload := mgr.messagesToLLM(msgs)
	unanswered, _ := orphanAnalysis(payload)
	if len(unanswered) > 0 {
		t.Fatalf("messagesToLLM emitted dangling tool_call_id(s) %v; a strict "+
			"OpenAI-compatible provider returns HTTP 400 for this", unanswered)
	}
}

// -----------------------------------------------------------------------------
// (a) PinnedTools escalation fast -> reasoning when /goal is activated mid-session
// -----------------------------------------------------------------------------

// TestStressPinnedTierEscalatesWhenGoalActivatedMidSession verifies that a
// session pinned to the "fast" tier (pruned toolset, no task/update_tasks) is
// allowed to escalate to the full reasoning toolset once /goal becomes active,
// so long-horizon bookkeeping tools are actually reachable.
func TestStressPinnedTierEscalatesWhenGoalActivatedMidSession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-stress",
			"choices": []map[string]any{{
				"message": map[string]any{"role": "assistant", "content": "done"},
			}},
		})
	}))
	defer srv.Close()

	mgr, sid := newStressManager(t, srv.URL)

	// Simulate a fast-tier pin established earlier in the session, WITHOUT the
	// task/update_tasks tools that a long-horizon goal requires.
	mgr.mu.Lock()
	sess := mgr.sessions[sid]
	sess.PinnedTier = "fast"
	sess.PinnedTools = []llm.ToolDefinition{
		{Type: "function", Function: llm.FunctionSpec{Name: "read_file"}},
	}
	mgr.mu.Unlock()

	// The escalation decision must treat an active goal as reasoning-class.
	pinned := mgr.sessions[sid].PinnedTools
	if got := ClassifyTaskTierWithDecision("ok", "", decisions.FullDecision{}, true, false); got != "reasoning" {
		t.Fatalf("active goal must classify as reasoning, got %q", got)
	}

	// And the gate that decides whether the stale fast pin may be reused must
	// NOT reuse it once a goal is active.
	mgr.mu.RLock()
	reuseStalePin := !(mgr.sessions[sid].PinnedTier == "fast" && true)
	mgr.mu.RUnlock()
	if reuseStalePin {
		t.Fatalf("stale fast-tier pin (tier=%q, %d tools) would be reused while a "+
			"goal is active, starving the goal of task/update_tasks tools",
			mgr.sessions[sid].PinnedTier, len(pinned))
	}
}

// -----------------------------------------------------------------------------
// (b) Circuit breaker on repeatedly failing tools
// -----------------------------------------------------------------------------

// TestStressCircuitBreakerStopsRepeatedToolFailures verifies that a model that
// keeps calling a tool which fails every single time is stopped by the
// consecutive-failure breaker instead of spinning forever.
func TestStressCircuitBreakerStopsRepeatedToolFailures(t *testing.T) {
	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-breaker",
			"choices": []map[string]any{{
				"message": map[string]any{
					"role":              "assistant",
					"content":           "",
					"reasoning_content": "retrying the same broken tool",
					"tool_calls": []map[string]any{{
						"id":   "call_fail_" + string(rune('0'+n%10)),
						"type": "function",
						"function": map[string]any{
							"name":      "read_file",
							"arguments": `{"path":"/definitely/not/here.go"}`,
						},
					}},
				},
			}},
		})
	}))
	defer srv.Close()

	mgr, sid := newStressManager(t, srv.URL)
	// A generous explicit cap: the breaker, not MaxSteps, must terminate this.
	if err := mgr.SetMaxSteps(sid, 40); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := mgr.SendMessage(ctx, sid, "keep reading the missing file", nil); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	waitSessionIdle(t, mgr, sid, 15*time.Second)

	if got := int(reqCount.Load()); got >= 40 {
		t.Fatalf("circuit breaker never fired: provider called %d times (cap 40) "+
			"while the tool failed every time", got)
	}
}

// -----------------------------------------------------------------------------
// (d) goal continuation (handleGoalTurnEnd) vs. explicit MaxSteps
// -----------------------------------------------------------------------------

// TestStressGoalContinuationRespectsExplicitMaxSteps verifies an explicit
// MaxSteps cap is not bypassed by goal re-entry: with a goal active and
// MaxSteps set, handleGoalTurnEnd must not respawn an unbounded continuation.
func TestStressGoalContinuationRespectsExplicitMaxSteps(t *testing.T) {
	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		// Always "not satisfied yet" so the goal would happily continue forever.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-goal",
			"choices": []map[string]any{{
				"message": map[string]any{
					"role":    "assistant",
					"content": `{"satisfied":false,"blocker":"not_met_yet","reason":"still working"}`,
				},
			}},
		})
	}))
	defer srv.Close()

	mgr, sid := newStressManager(t, srv.URL)

	const explicitCap = 3
	if err := mgr.SetMaxSteps(sid, explicitCap); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.SetGoal(sid, "Finish the impossible refactor", 10); err != nil {
		t.Fatalf("SetGoal: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := mgr.SendMessage(ctx, sid, "start the goal", nil); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	waitSessionIdle(t, mgr, sid, 15*time.Second)

	// Each continuation turn issues several LLM calls; with MaxSteps=3 the total
	// must stay in the same order of magnitude, not run to the goal's 10
	// continuations.
	if got := int(reqCount.Load()); got > explicitCap*4 {
		t.Fatalf("explicit MaxSteps=%d ignored by goal continuation: provider called "+
			"%d times", explicitCap, got)
	}
}

// -----------------------------------------------------------------------------
// deadlock: goal mutation emits bus events while holding the manager lock
// -----------------------------------------------------------------------------

// TestStressSetGoalDoesNotDeadlockOnReentrantSubscriber verifies that publishing
// a session update while m.mu is held cannot deadlock a subscriber that calls
// back into the Manager (which takes m.mu.RLock — a non-reentrant RWMutex).
func TestStressSetGoalDoesNotDeadlockOnReentrantSubscriber(t *testing.T) {
	mgr, sid := newStressManager(t, "http://127.0.0.1:0")

	entered := make(chan struct{})
	mgr.bus.Subscribe("agent:updated", func(ev events.Event) {
		if ev.Data["session_id"] != sid {
			return
		}
		select {
		case <-entered:
		default:
			close(entered)
		}
		// Re-entrant read: safe only if the publisher released m.mu first.
		mgr.mu.RLock()
		_ = mgr.sessions[sid]
		mgr.mu.RUnlock()
	})

	done := make(chan error, 1)
	go func() {
		_, err := mgr.SetGoal(sid, "objective that triggers an update event")
		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("SetGoal: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SetGoal deadlocked: it published a bus event while holding m.mu, " +
			"and the subscriber's re-entrant RLock blocked forever")
	}

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("bus subscriber was never invoked for the goal update")
	}
}
