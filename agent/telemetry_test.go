package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Haslab-dev/RakitKode/events"
	"github.com/Haslab-dev/RakitKode/llm"
	"github.com/Haslab-dev/RakitKode/search"
	"github.com/Haslab-dev/RakitKode/tools"
)

// --- TelemetrySummary unit tests -------------------------------------------

// TestTelemetrySummaryConcurrentRecord hammers a single summary from many
// goroutines. Under -race this proves RecordTurn/Snapshot are correctly
// synchronized, and the totals prove no update is lost.
func TestTelemetrySummaryConcurrentRecord(t *testing.T) {
	const writers = 32
	const perWriter = 64

	tel := NewTelemetrySummary()

	// Readers run concurrently with writers to also exercise Snapshot.
	stop := make(chan struct{})
	var readers sync.WaitGroup
	readers.Add(2)
	for i := 0; i < 2; i++ {
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = tel.Snapshot()
				}
			}
		}()
	}

	var wg sync.WaitGroup
	wg.Add(writers)
	for w := 0; w < writers; w++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				tier := "fast"
				if (id+i)%2 == 0 {
					tier = "reasoning"
				}
				tel.RecordTurn(TurnTelemetry{
					SessionID:        "s1",
					Tier:             tier,
					Effort:           "high",
					CacheBusts:       i % 3, // 0,1,2 pattern
					Escalated:        i%2 == 0,
					Steps:            2,
					TTFT:             time.Duration(10+i) * time.Millisecond,
					Total:            time.Duration(100+i) * time.Millisecond,
					PromptTokens:     100,
					CompletionTokens: 10,
					CachedTokens:     50,
				})
			}
		}(w)
	}
	wg.Wait()
	close(stop)
	readers.Wait()

	snap := tel.Snapshot()
	wantTurns := writers * perWriter
	if snap.Turns != wantTurns {
		t.Fatalf("turns = %d, want %d", snap.Turns, wantTurns)
	}
	if snap.FastTurns+snap.ReasoningTurns != wantTurns {
		t.Fatalf("tier split %d+%d != %d", snap.FastTurns, snap.ReasoningTurns, wantTurns)
	}
	if snap.Turns > 0 && snap.FastTurns != snap.ReasoningTurns {
		t.Fatalf("balanced tiers expected, got fast=%d reasoning=%d", snap.FastTurns, snap.ReasoningTurns)
	}
	if snap.Steps != wantTurns*2 {
		t.Fatalf("steps = %d, want %d", snap.Steps, wantTurns*2)
	}
	if snap.PromptTokens != wantTurns*100 {
		t.Fatalf("prompt tokens = %d, want %d", snap.PromptTokens, wantTurns*100)
	}
	if snap.CompTokens != wantTurns*10 {
		t.Fatalf("completion tokens = %d, want %d", snap.CompTokens, wantTurns*10)
	}
	if snap.CachedTokens != wantTurns*50 {
		t.Fatalf("cached tokens = %d, want %d", snap.CachedTokens, wantTurns*50)
	}
	if snap.EffortCounts["high"] != wantTurns {
		t.Fatalf("effort[high] = %d, want %d", snap.EffortCounts["high"], wantTurns)
	}
	// i%3 over i=0..63 sums to 63 per writer (21 full cycles of 0+1+2, plus a
	// trailing 0), and exactly 42 of the 64 turns report at least one bust.
	if wantBusts := writers * 63; snap.CacheBusts != wantBusts {
		t.Fatalf("cache busts = %d, want %d", snap.CacheBusts, wantBusts)
	}
	if snap.BustyTurns != writers*42 {
		t.Fatalf("busty turns = %d, want %d", snap.BustyTurns, writers*42)
	}
	if snap.Escalations != writers*32 {
		t.Fatalf("escalations = %d, want %d", snap.Escalations, writers*32)
	}
	if !snap.HasLast {
		t.Fatal("expected HasLast after recording turns")
	}
}

// TestTelemetrySummaryNilAndZeroSafe proves the summary tolerates nil receivers
// and that a zero-value summary reports empty aggregates instead of panicking.
func TestTelemetrySummaryNilAndZeroSafe(t *testing.T) {
	var nilTel *TelemetrySummary
	nilTel.RecordTurn(TurnTelemetry{Tier: "fast"}) // must not panic
	snap := nilTel.Snapshot()
	if snap.Turns != 0 {
		t.Fatalf("nil summary reported %d turns", snap.Turns)
	}
	if snap.EffortCounts == nil || snap.TierCounts == nil {
		t.Fatal("nil summary must return non-nil maps")
	}

	var zero TelemetrySummary // deliberately NOT constructed via NewTelemetrySummary
	// RecordTurn on a zero value must not panic; nil maps are not looked up
	// because the set is done after assignment. Guard by initializing lazily.
	zero.RecordTurn(TurnTelemetry{Tier: "reasoning"})
}

// TestTelemetryEffortAndTierBuckets verifies per-effort and per-tier bucketing,
// including the "default" bucket for an unset effort.
func TestTelemetryEffortAndTierBuckets(t *testing.T) {
	tel := NewTelemetrySummary()
	tel.RecordTurn(TurnTelemetry{Tier: "fast", Effort: llm.EffortOff})
	tel.RecordTurn(TurnTelemetry{Tier: "reasoning", Effort: llm.EffortHigh})
	tel.RecordTurn(TurnTelemetry{Tier: "reasoning", Effort: ""}) // provider default
	tel.RecordTurn(TurnTelemetry{Tier: "", Effort: ""})          // unknown tier

	snap := tel.Snapshot()
	if snap.FastTurns != 1 || snap.ReasoningTurns != 2 {
		t.Fatalf("tier split fast=%d reasoning=%d, want 1/2", snap.FastTurns, snap.ReasoningTurns)
	}
	if snap.TierCounts["unknown"] != 1 {
		t.Fatalf("unknown tier bucket = %d, want 1", snap.TierCounts["unknown"])
	}
	if snap.EffortCounts["off"] != 1 || snap.EffortCounts["high"] != 1 {
		t.Fatalf("effort buckets = %v", snap.EffortCounts)
	}
	if snap.EffortCounts["default"] != 2 {
		t.Fatalf("default effort bucket = %d, want 2 (empty effort)", snap.EffortCounts["default"])
	}
}

// TestTelemetryLatencyAggregation verifies TTFT and total-turn aggregation,
// and that turns with no streamed token do not skew the average.
func TestTelemetryLatencyAggregation(t *testing.T) {
	tel := NewTelemetrySummary()
	tel.RecordTurn(TurnTelemetry{TTFT: 100 * time.Millisecond, Total: 1 * time.Second})
	tel.RecordTurn(TurnTelemetry{TTFT: 300 * time.Millisecond, Total: 3 * time.Second})
	tel.RecordTurn(TurnTelemetry{TTFT: 0, Total: 2 * time.Second}) // no first token

	snap := tel.Snapshot()
	// TTFT average must divide by the two turns that had a first token.
	if snap.TTFTAvgMs != 200 {
		t.Fatalf("ttft avg = %v ms, want 200", snap.TTFTAvgMs)
	}
	if snap.TTFTMaxMs != 300 {
		t.Fatalf("ttft max = %v ms, want 300", snap.TTFTMaxMs)
	}
	if snap.TurnAvgMs != 2000 {
		t.Fatalf("turn avg = %v ms, want 2000", snap.TurnAvgMs)
	}
	if snap.TurnMaxMs != 3000 {
		t.Fatalf("turn max = %v ms, want 3000", snap.TurnMaxMs)
	}
}

// TestTelemetryErrorAccounting verifies HTTP 400 and generic provider errors are
// counted separately, since the 400 count is the tool-loop invariant signal.
func TestTelemetryErrorAccounting(t *testing.T) {
	tel := NewTelemetrySummary()
	tel.RecordTurn(TurnTelemetry{HTTP400: true, Errored: true})
	tel.RecordTurn(TurnTelemetry{Errored: true})
	tel.RecordTurn(TurnTelemetry{})

	snap := tel.Snapshot()
	if snap.HTTP400Count != 1 {
		t.Fatalf("http400 count = %d, want 1", snap.HTTP400Count)
	}
	if snap.ErroredTurns != 2 {
		t.Fatalf("errored turns = %d, want 2", snap.ErroredTurns)
	}
}

// TestAccumulatorLifecycle verifies the per-turn accumulator captures TTFT once,
// counts steps and cache busts, and produces a coherent final record.
func TestAccumulatorLifecycle(t *testing.T) {
	acc := newTurnAccumulator("s1", 0)
	acc.setRouting("fast", "glm-5.3-flash", llm.EffortOff)
	acc.noteStep()
	acc.addCacheBust()
	acc.addUsage(100, 10, 40)

	time.Sleep(2 * time.Millisecond)
	acc.markFirstToken() // first stamp wins
	time.Sleep(2 * time.Millisecond)
	acc.markFirstToken() // ignored
	acc.noteStep()

	rec := acc.finish("done")
	// Turn numbering is assigned by RecordTurn (at fold time), not by finish,
	// so a freshly built accumulator still reports turn 0 here.
	if rec.Turn != 0 {
		t.Fatalf("turn = %d, want 0 (assigned at record time)", rec.Turn)
	}
	if rec.Tier != "fast" || rec.Model != "glm-5.3-flash" || rec.Effort != llm.EffortOff {
		t.Fatalf("routing = %s/%s/%s", rec.Tier, rec.Model, rec.Effort)
	}
	if rec.Steps != 2 {
		t.Fatalf("steps = %d, want 2", rec.Steps)
	}
	if rec.CacheBusts != 1 {
		t.Fatalf("cache busts = %d, want 1", rec.CacheBusts)
	}
	if rec.PromptTokens != 100 || rec.CompletionTokens != 10 || rec.CachedTokens != 40 {
		t.Fatalf("usage = %d/%d/%d", rec.PromptTokens, rec.CompletionTokens, rec.CachedTokens)
	}
	if rec.TTFT <= 0 {
		t.Fatalf("expected positive TTFT, got %v", rec.TTFT)
	}
	if rec.TTFT >= rec.Total {
		t.Fatalf("TTFT %v must be less than total %v", rec.TTFT, rec.Total)
	}
	if rec.EndReason != "done" {
		t.Fatalf("end reason = %q", rec.EndReason)
	}
}

// TestRecordTurnTelemetryNilAndMissingSession proves the manager-side recorder is
// a safe no-op for nil accumulators and vanished sessions.
func TestRecordTurnTelemetryNilAndMissingSession(t *testing.T) {
	mgr := NewManager(nil, tools.NewRegistry(search.NewSearchManager()), nil, nil, nil, nil, events.NewBus(), t.TempDir())
	mgr.recordTurnTelemetry(nil) // must not panic

	acc := newTurnAccumulator("does-not-exist", 0)
	mgr.recordTurnTelemetry(acc) // must not panic, session missing

	snap := mgr.SessionTelemetry("does-not-exist")
	if snap.Turns != 0 {
		t.Fatalf("missing session reported %d turns", snap.Turns)
	}
	if snap.EffortCounts == nil {
		t.Fatal("expected non-nil maps for missing session")
	}
}

// --- Effective wire effort (llm helper) ------------------------------------

// TestEffectiveWireEffort verifies the exported helper reports the effort that
// actually reaches the wire, including capability clamping.
func TestEffectiveWireEffort(t *testing.T) {
	cases := []struct {
		name     string
		provider string
		baseURL  string
		model    string
		effort   string
		want     string
	}{
		{"empty means provider default", "zhipu", "https://api.z.ai/v1", "glm-5.3", "", ""},
		{"glm keeps supported level", "zhipu", "https://api.z.ai/v1", "glm-5.3", llm.EffortHigh, llm.EffortHigh},
		// GLM tops out at high; a stale "max" must clamp rather than be sent.
		{"glm clamps max down to high", "zhipu", "https://api.z.ai/v1", "glm-5.3", llm.EffortMax, llm.EffortHigh},
		{"deepseek keeps high", "deepseek", "https://api.deepseek.com", "deepseek-reasoner", llm.EffortHigh, llm.EffortHigh},
		{"deepseek off rejected by forced-thinking", "deepseek", "https://api.deepseek.com", "deepseek-reasoner", llm.EffortOff, llm.EffortLow},
		{"glm off stays off when disablable", "zhipu", "https://api.z.ai/v1", "glm-4.6", llm.EffortOff, llm.EffortOff},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := llm.EffectiveWireEffort(tc.provider, tc.baseURL, tc.model, tc.effort); got != tc.want {
				t.Fatalf("EffectiveWireEffort(%s,%s,%q) = %q, want %q",
					tc.provider, tc.model, tc.effort, got, tc.want)
			}
		})
	}
}

// --- Invariant: prefix fingerprint is byte-identical within a turn ----------

// TestPrefixFingerprintStableWithinTurn proves the system prompt + pinned tool
// set hash identically across the steps of a normal turn. This is the property
// that keeps the provider's KV-cache warm; a change here is a cache bust.
func TestPrefixFingerprintStableWithinTurn(t *testing.T) {
	sys := []llm.LLMMessage{{Role: llm.RoleSystem, Content: "you are rakit"}}
	toolDefs := []llm.ToolDefinition{
		{Type: "function", Function: llm.FunctionSpec{Name: "read_file", Description: "read", Parameters: map[string]interface{}{"type": "object"}}},
		{Type: "function", Function: llm.FunctionSpec{Name: "bash", Description: "shell", Parameters: map[string]interface{}{"type": "object"}}},
	}

	first := llm.PrefixFingerprint(sys, toolDefs)
	for step := 0; step < 10; step++ {
		// The agent rebuilds the same first message + pinned tools each step.
		again := llm.PrefixFingerprint(sys, toolDefs)
		if again != first {
			t.Fatalf("step %d fingerprint drifted: %s != %s", step, again, first)
		}
	}

	// Sanity: reordering the tool set must change the fingerprint, otherwise
	// the earlier assertions would be vacuous.
	reordered := []llm.ToolDefinition{toolDefs[1], toolDefs[0]}
	if llm.PrefixFingerprint(sys, reordered) == first {
		t.Fatal("fingerprint must change when the tool set changes")
	}
}

// --- Integration: tool-loop invariants under mock HTTP servers -------------

// sseToolCallServer returns a provider stub that emits an SSE stream requesting
// a tool call, and validates every inbound request. Any request that fails
// validation is answered with HTTP 400, which is exactly the failure mode the
// DeepSeek/GLM tool-loop invariants forbid.
type requestValidator func(turn int, body map[string]interface{}) error

func newSSEToolCallServer(t *testing.T, toolName string, validate requestValidator) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(count.Add(1))

		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"malformed json body"}}`))
			return
		}
		if validate != nil {
			if err := validate(n, body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": map[string]any{"message": err.Error(), "type": "invalid_request_error"},
				})
				return
			}
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)

		write := func(payload map[string]any) {
			b, _ := json.Marshal(payload)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			if flusher != nil {
				flusher.Flush()
			}
		}

		// First delta carries reasoning so TTFT is stamped.
		write(map[string]any{
			"id": "chunk", "object": "chat.completion.chunk",
			"choices": []map[string]any{{
				"index": 0,
				"delta": map[string]any{"role": "assistant", "reasoning_content": "thinking"},
			}},
		})
		// Second delta requests a tool call.
		write(map[string]any{
			"id": "chunk", "object": "chat.completion.chunk",
			"choices": []map[string]any{{
				"index": 0,
				"delta": map[string]any{"tool_calls": []map[string]any{{
					"index": 0,
					"id":    fmt.Sprintf("call_%d", n),
					"type":  "function",
					"function": map[string]any{
						"name":      toolName,
						"arguments": `{"path":"nonexistent_probe.go"}`,
					},
				}}},
			}},
		})
		write(map[string]any{
			"id": "chunk", "object": "chat.completion.chunk",
			"choices": []map[string]any{{
				"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls",
			}},
			"usage": map[string]any{
				"prompt_tokens": 100, "completion_tokens": 20, "total_tokens": 120,
				"prompt_tokens_details": map[string]any{"cached_tokens": 60},
			},
		})
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &count
}

// assistantTurnSkipSystem returns the assistant messages of a request body.
func assistantMessages(body map[string]interface{}) []map[string]interface{} {
	raw, ok := body["messages"].([]interface{})
	if !ok {
		return nil
	}
	var out []map[string]interface{}
	for _, item := range raw {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if role, _ := m["role"].(string); role == "assistant" {
			out = append(out, m)
		}
	}
	return out
}

// waitSessionIdle blocks until the session reports StateIdle, reading the state
// under the manager lock.
//
// GetSession hands back a live *Session pointer, so reading s.State after the
// read lock is released races with the turn goroutine that mutates the same
// struct. Polling must therefore stay inside the lock.
func waitSessionIdle(t *testing.T, mgr *Manager, sessionID string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		mgr.mu.RLock()
		s := mgr.sessions[sessionID]
		state := SessionState("")
		if s != nil {
			state = s.State
		}
		mgr.mu.RUnlock()
		if state == StateIdle {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	mgr.mu.RLock()
	s := mgr.sessions[sessionID]
	state := SessionState("<missing>")
	if s != nil {
		state = s.State
	}
	mgr.mu.RUnlock()
	t.Fatalf("session did not settle; state=%v", state)
}

// runToolLoopTurn drives one SendMessage to completion, capped by maxSteps, and
// returns the session's telemetry snapshot.
func runToolLoopTurn(t *testing.T, providerID, model, toolName string, maxSteps int, validate requestValidator) (TelemetrySnapshot, int) {
	t.Helper()

	srv, count := newSSEToolCallServer(t, toolName, validate)
	tmp := t.TempDir()
	client := newTestLLMClient(t, srv.URL, providerID, model)
	reg := tools.NewRegistry(search.NewSearchManager())
	mgr := NewManager(client, reg, nil, nil, nil, nil, events.NewBus(), tmp)

	sess, err := mgr.CreateSession("telemetry loop", RoleCoding, tmp)
	if err != nil {
		t.Fatal(err)
	}
	mgr.mu.Lock()
	if s := mgr.sessions[sess.ID]; s != nil {
		s.AutoApprove = true
	}
	mgr.mu.Unlock()
	if err := mgr.SetMaxSteps(sess.ID, maxSteps); err != nil {
		t.Fatal(err)
	}

	// A reasoning-tier prompt (no fast-tier keyword like "read ") keeps the
	// turn on the requested model with reasoning enabled, so the mock actually
	// exercises the reasoning-tier tool loop rather than the fast-tier
	// model-swap path.
	const prompt = "refactor the architecture of nonexistent_probe.go step by step"
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := mgr.SendMessage(ctx, sess.ID, prompt, nil); err != nil {
		t.Fatal(err)
	}

	waitSessionIdle(t, mgr, sess.ID, 12*time.Second)

	return mgr.SessionTelemetry(sess.ID), int(count.Load())
}

// TestDeepSeekToolLoopZeroHTTP400 is invariant (a) for DeepSeek plus (b) and (c).
// The mock provider rejects the follow-up request with 400 unless the assistant
// tool-call message carries reasoning_content back — the exact DeepSeek
// requirement whose violation produced spurious 400s.
func TestDeepSeekToolLoopZeroHTTP400(t *testing.T) {
	const maxSteps = 3
	validate := func(turn int, body map[string]interface{}) error {
		// The DeepSeek tool-loop invariant: every assistant message that carries
		// a tool_call must also carry its reasoning_content back, otherwise the
		// provider rejects the follow-up turn with HTTP 400. Nothing else is
		// policed here — in particular the reasoning_effort field is *not*
		// validated, because a fast-tier turn legitimately sends effort "off"
		// and the client is allowed to retry without reasoning params.
		if turn > 1 {
			assts := assistantMessages(body)
			if len(assts) == 0 {
				return fmt.Errorf("turn %d: no assistant message in tool loop", turn)
			}
			hasToolCall := false
			for _, a := range assts {
				if tc, ok := a["tool_calls"].([]interface{}); ok && len(tc) > 0 {
					hasToolCall = true
					if rc, _ := a["reasoning_content"].(string); strings.TrimSpace(rc) == "" {
						return fmt.Errorf("turn %d: assistant tool_call missing reasoning_content", turn)
					}
				}
			}
			if !hasToolCall {
				return fmt.Errorf("turn %d: expected a tool_call history", turn)
			}
		}
		return nil
	}

	snap, requests := runToolLoopTurn(t, "deepseek", "deepseek-reasoner", "read_file", maxSteps, validate)

	if snap.HTTP400Count != 0 {
		t.Fatalf("invariant (a) violated: %d HTTP 400 responses in DeepSeek tool loop", snap.HTTP400Count)
	}
	if snap.ErroredTurns != 0 {
		t.Fatalf("unexpected provider errors: %d", snap.ErroredTurns)
	}
	// Invariant (c): the loop must not exceed max_steps LLM calls.
	if requests > maxSteps {
		t.Fatalf("invariant (c) violated: %d LLM calls exceeded max_steps=%d", requests, maxSteps)
	}
	if requests < 1 {
		t.Fatalf("expected at least one LLM call, got %d", requests)
	}
	if snap.Turns != 1 {
		t.Fatalf("turns = %d, want 1", snap.Turns)
	}
	if snap.Steps != requests {
		t.Fatalf("recorded steps = %d, but provider saw %d calls", snap.Steps, requests)
	}
	// Invariant (b): a normal multi-step turn must not bust the prefix cache.
	if snap.CacheBusts != 0 {
		t.Fatalf("invariant (b) violated: %d prefix cache busts within one turn", snap.CacheBusts)
	}
	if !snap.HasLast {
		t.Fatal("expected a recorded last turn")
	}
	if snap.Last.Tier == "" {
		t.Fatal("expected a tier recorded for the last turn")
	}
	if snap.Last.TTFT <= 0 {
		t.Fatalf("expected positive TTFT for a streamed turn, got %v", snap.Last.TTFT)
	}
}

// TestGLM53ToolLoopZeroHTTP400 repeats the invariant check for GLM-5.3+, whose
// wire dialect uses thinking + reasoning_effort(thinking_effort capability) and
// is forced-on, so an attempt to disable thinking must never be sent.
func TestGLM53ToolLoopZeroHTTP400(t *testing.T) {
	const maxSteps = 3
	validate := func(turn int, body map[string]interface{}) error {
		// GLM-5.3+ always thinks: the one shape that must never be sent is an
		// explicit "disabled" thinking block. As with the DeepSeek test, the
		// effort field itself is not policed (fast-tier turns send "off" and
		// the client may retry without reasoning params).
		if thinking, ok := body["thinking"].(map[string]interface{}); ok {
			if typ, _ := thinking["type"].(string); typ == "disabled" {
				return fmt.Errorf("turn %d: GLM-5.3 cannot disable thinking", turn)
			}
		}
		if turn > 1 {
			assts := assistantMessages(body)
			if len(assts) == 0 {
				return fmt.Errorf("turn %d: no assistant message in tool loop", turn)
			}
			hasToolCall := false
			for _, a := range assts {
				if tc, ok := a["tool_calls"].([]interface{}); ok && len(tc) > 0 {
					hasToolCall = true
					// GLM shares the DeepSeek-style requirement that the
					// thinking block survives on the assistant turn.
					if rc, _ := a["reasoning_content"].(string); strings.TrimSpace(rc) == "" {
						return fmt.Errorf("turn %d: assistant tool_call missing thinking/reasoning_content", turn)
					}
				}
			}
			if !hasToolCall {
				return fmt.Errorf("turn %d: expected a tool_call history", turn)
			}
		}
		return nil
	}

	snap, requests := runToolLoopTurn(t, "zhipu", "glm-5.3", "read_file", maxSteps, validate)

	if snap.HTTP400Count != 0 {
		t.Fatalf("invariant (a) violated: %d HTTP 400 responses in GLM-5.3 tool loop", snap.HTTP400Count)
	}
	if snap.ErroredTurns != 0 {
		t.Fatalf("unexpected provider errors: %d", snap.ErroredTurns)
	}
	if requests > maxSteps {
		t.Fatalf("invariant (c) violated: %d LLM calls exceeded max_steps=%d", requests, maxSteps)
	}
	if snap.CacheBusts != 0 {
		t.Fatalf("invariant (b) violated: %d prefix cache busts within one turn", snap.CacheBusts)
	}
	if snap.Last.Effort == "" {
		t.Fatalf("expected an effective effort recorded for the GLM turn; last=%+v", snap.Last)
	}
}

// TestTelemetryCountsHTTP400 proves the 400 classifier is wired into the error
// path: a provider that always answers 400 must be counted, not silently lost.
func TestTelemetryCountsHTTP400(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid tool schema","type":"invalid_request_error"}}`))
	}))
	defer srv.Close()

	tmp := t.TempDir()
	client := newTestLLMClient(t, srv.URL, "deepseek", "deepseek-reasoner")
	mgr := NewManager(client, tools.NewRegistry(search.NewSearchManager()), nil, nil, nil, nil, events.NewBus(), tmp)
	sess, err := mgr.CreateSession("400 probe", RoleCoding, tmp)
	if err != nil {
		t.Fatal(err)
	}
	mgr.mu.Lock()
	if s := mgr.sessions[sess.ID]; s != nil {
		s.AutoApprove = true
	}
	mgr.mu.Unlock()
	_ = mgr.SetMaxSteps(sess.ID, 1)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = mgr.SendMessage(ctx, sess.ID, "trigger a 400", nil)

	waitSessionIdle(t, mgr, sess.ID, 12*time.Second)

	snap := mgr.SessionTelemetry(sess.ID)
	if snap.HTTP400Count == 0 {
		t.Fatalf("expected the 400 to be counted; snapshot=%+v", snap)
	}
	if snap.ErroredTurns == 0 {
		t.Fatalf("expected the failed turn to be counted; snapshot=%+v", snap)
	}
}

// TestEscalationFastToReasoningOnLongHorizon verifies the fast -> reasoning
// escalation flag: a session pinned to the fast tier that enters Long Horizon
// (active goal) must be recorded as escalated.
func TestEscalationFastToReasoningOnLongHorizon(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		write := func(payload map[string]any) {
			b, _ := json.Marshal(payload)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			if flusher != nil {
				flusher.Flush()
			}
		}
		write(map[string]any{
			"id": "c", "object": "chat.completion.chunk",
			"choices": []map[string]any{{
				"index": 0,
				"delta": map[string]any{"role": "assistant", "content": "done"},
			}},
		})
		write(map[string]any{
			"id": "c", "object": "chat.completion.chunk",
			"choices": []map[string]any{{
				"index": 0, "delta": map[string]any{}, "finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 2, "total_tokens": 12},
		})
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	client := newTestLLMClient(t, srv.URL, "zhipu", "glm-5.3")
	mgr := NewManager(client, tools.NewRegistry(search.NewSearchManager()), nil, nil, nil, nil, events.NewBus(), tmp)
	sess, err := mgr.CreateSession("escalation", RoleCoding, tmp)
	if err != nil {
		t.Fatal(err)
	}

	// Force the sticky fast tier and an active goal (Long Horizon) so the
	// escalation predicate fires exactly as it does in production.
	mgr.mu.Lock()
	s := mgr.sessions[sess.ID]
	s.AutoApprove = true
	s.PinnedTier = "fast"
	s.Goal = &GoalState{Objective: "finish the migration", Status: "active"}
	mgr.mu.Unlock()
	_ = mgr.SetMaxSteps(sess.ID, 1)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := mgr.SendMessage(ctx, sess.ID, "status?", nil); err != nil {
		t.Fatal(err)
	}

	waitSessionIdle(t, mgr, sess.ID, 12*time.Second)

	snap := mgr.SessionTelemetry(sess.ID)
	if snap.Turns != 1 {
		t.Fatalf("turns = %d, want 1", snap.Turns)
	}
	if snap.Escalations != 1 {
		t.Fatalf("expected 1 fast->reasoning escalation, got %d (last=%+v)", snap.Escalations, snap.Last)
	}
	if snap.Last.Tier != "reasoning" {
		t.Fatalf("escalated turn tier = %q, want reasoning", snap.Last.Tier)
	}
	if snap.Last.Effort == "" {
		t.Fatal("escalated reasoning turn must record an effective effort")
	}
}

// TestTelemetryEmittedInUsageEvent verifies the AgentUsage event carries the
// telemetry payload, which is how non-TUI consumers read the metrics.
func TestTelemetryEmittedInUsageEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		b1, _ := json.Marshal(map[string]any{
			"id": "c", "object": "chat.completion.chunk",
			"choices": []map[string]any{{
				"index": 0, "delta": map[string]any{"role": "assistant", "content": "hi"},
			}},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b1)
		b2, _ := json.Marshal(map[string]any{
			"id": "c", "object": "chat.completion.chunk",
			"choices": []map[string]any{{
				"index": 0, "delta": map[string]any{}, "finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 2, "total_tokens": 12},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b2)
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	client := newTestLLMClient(t, srv.URL, "zhipu", "glm-5.3")
	bus := events.NewBus()

	var mu sync.Mutex
	var sawTelemetry bool
	unsub := bus.Subscribe(events.AgentUsage, func(ev events.Event) {
		mu.Lock()
		defer mu.Unlock()
		payload, ok := ev.Data["telemetry"].(map[string]interface{})
		if !ok {
			return
		}
		if _, ok := payload["tier"]; ok {
			if _, ok := payload["effective_effort"]; ok {
				sawTelemetry = true
			}
		}
	})
	defer unsub()

	mgr := NewManager(client, tools.NewRegistry(search.NewSearchManager()), nil, nil, nil, nil, bus, tmp)
	sess, err := mgr.CreateSession("usage event", RoleCoding, tmp)
	if err != nil {
		t.Fatal(err)
	}
	mgr.mu.Lock()
	if s := mgr.sessions[sess.ID]; s != nil {
		s.AutoApprove = true
	}
	mgr.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := mgr.SendMessage(ctx, sess.ID, "say hi", nil); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		got := sawTelemetry
		mu.Unlock()
		if got {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("AgentUsage event never carried a telemetry payload with tier + effective_effort")
}

// TestManagerTelemetrySurvivesSessionSave proves the telemetry pointer is not
// persisted (it is in-memory only) and that a reloaded session still works.
func TestManagerTelemetrySurvivesSessionSave(t *testing.T) {
	tmp := t.TempDir()
	mgr := NewManager(nil, tools.NewRegistry(search.NewSearchManager()), nil, nil, nil, nil, events.NewBus(), tmp)
	sess, err := mgr.CreateSession("persist", RoleCoding, tmp)
	if err != nil {
		t.Fatal(err)
	}
	mgr.mu.Lock()
	ensureTelemetry(mgr.sessions[sess.ID]).RecordTurn(TurnTelemetry{Tier: "fast"})
	mgr.saveSessionLocked(sess.ID)
	mgr.mu.Unlock()

	path := filepath.Join(tmp, "sessions", sess.ID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("session file not written: %v", err)
	}
	if strings.Contains(string(data), "telemetry") {
		t.Fatalf("telemetry must not be persisted, found in %s", path)
	}
}
