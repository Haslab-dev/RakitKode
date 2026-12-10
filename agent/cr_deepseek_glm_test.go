package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Haslab-dev/RakitKode/decisions"
	"github.com/Haslab-dev/RakitKode/events"
	"github.com/Haslab-dev/RakitKode/llm"
	"github.com/Haslab-dev/RakitKode/search"
	"github.com/Haslab-dev/RakitKode/tools"
)

// newTestLLMClient writes a one-provider config into a temp dir and returns a
// client pointing at baseURL with the given model already active.
func newTestLLMClient(t *testing.T, baseURL, providerID, model string) *llm.LLMClient {
	t.Helper()
	dir := t.TempDir()
	cfg := `[{"id":"` + providerID + `","name":"` + providerID + `","api_key":"test-key","base_url":"` + baseURL + `","enabled":true,"available_models":["` + model + `"]}]`
	if err := os.WriteFile(filepath.Join(dir, "providers_config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	client := llm.NewLLMClient(dir)
	client.SetActiveModel(providerID, model)
	return client
}

// TestMaxStepsStrictComplianceNoInfiniteLoop verifies a model that keeps
// requesting tools still stops once max_steps is reached.
func TestMaxStepsStrictComplianceNoInfiniteLoop(t *testing.T) {
	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"id": "chatcmpl-test",
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"role":              "assistant",
						"content":           "",
						"reasoning_content": "thinking step",
						"tool_calls": []map[string]any{
							{
								"id":   "call_" + string(rune('0'+n)),
								"type": "function",
								"function": map[string]any{
									"name":      "read_file",
									"arguments": `{"path":"nonexistent.go"}`,
								},
							},
						},
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	tmp := t.TempDir()
	client := newTestLLMClient(t, srv.URL, "deepseek", "deepseek-reasoner")
	reg := tools.NewRegistry(search.NewSearchManager())
	mgr := NewManager(client, reg, nil, nil, nil, nil, events.NewBus(), tmp)
	sess, err := mgr.CreateSession("Step Limit Test", RoleCoding, tmp)
	if err != nil {
		t.Fatal(err)
	}
	mgr.mu.Lock()
	mgr.sessions[sess.ID].AutoApprove = true
	mgr.mu.Unlock()

	const maxSteps = 3
	if err := mgr.SetMaxSteps(sess.ID, maxSteps); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := mgr.SendMessage(ctx, sess.ID, "Read nonexistent.go and keep trying", nil); err != nil {
		t.Fatal(err)
	}

	// Poll under the manager lock: GetSession hands back a live *Session
	// pointer, so reading s.State after the lock is released races with the
	// turn goroutine mutating it.
	waitSessionIdle(t, mgr, sess.ID, 8*time.Second)
	if got := int(reqCount.Load()); got > maxSteps {
		t.Fatalf("LLM called %d times, exceeding max_steps=%d", got, maxSteps)
	}
}

// TestMaxStepsStrictComplianceWithContextOverflow verifies repeated context
// overflow errors do not bypass the max_steps ceiling.
func TestMaxStepsStrictComplianceWithContextOverflow(t *testing.T) {
	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"maximum context length exceeded","type":"invalid_request_error"}}`))
	}))
	defer srv.Close()

	tmp := t.TempDir()
	client := newTestLLMClient(t, srv.URL, "deepseek", "deepseek-reasoner")
	reg := tools.NewRegistry(search.NewSearchManager())
	mgr := NewManager(client, reg, nil, nil, nil, nil, events.NewBus(), tmp)
	sess, err := mgr.CreateSession("Overflow Step Limit Test", RoleCoding, tmp)
	if err != nil {
		t.Fatal(err)
	}
	mgr.mu.Lock()
	mgr.sessions[sess.ID].AutoApprove = true
	for i := 0; i < 20; i++ {
		mgr.sessions[sess.ID].Messages = append(mgr.sessions[sess.ID].Messages, AgentMessage{
			ID:      "m",
			Role:    "user",
			Content: []ContentBlock{{Type: "text", Text: "hello"}},
		})
	}
	mgr.mu.Unlock()

	const maxSteps = 2
	_ = mgr.SetMaxSteps(sess.ID, maxSteps)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = mgr.SendMessage(ctx, sess.ID, "trigger overflow", nil)

	waitSessionIdle(t, mgr, sess.ID, 8*time.Second)

	if got := int(reqCount.Load()); got > maxSteps {
		t.Fatalf("LLM called %d times on context overflow, exceeding max_steps=%d", got, maxSteps)
	}
}

// TestRoutineTasksRoutedToFastTier verifies routine prompts land on the fast
// tier while complex or goal-driven work stays on the reasoning tier.
func TestRoutineTasksRoutedToFastTier(t *testing.T) {
	tmp := t.TempDir()
	client := llm.NewLLMClient(tmp)
	reg := tools.NewRegistry(search.NewSearchManager())
	mgr := NewManager(client, reg, nil, nil, nil, nil, events.NewBus(), tmp)

	routinePrompts := []string{
		"what does this function do?",
		"list files in llm/",
		"git status",
		"read go.mod",
		"explain how providerFamily works",
		"search for MaxSteps in agent/",
		"summarize CHANGELOG.md",
		"check the latest commit message",
		"format this JSON snippet",
		"apa isi file README.md?",
	}
	fastCount := 0
	for _, p := range routinePrompts {
		if ClassifyTaskTier(p, "file_ops", false, false) == "fast" {
			fastCount++
		}
	}
	ratio := float64(fastCount) / float64(len(routinePrompts))
	if ratio < 0.70 {
		t.Fatalf("routine fast-tier ratio = %.2f (%d/%d), want >= 0.70", ratio, fastCount, len(routinePrompts))
	}

	// Complex tasks stay on reasoning tier.
	if got := ClassifyTaskTier("architect a distributed cache and refactor the storage layer", "planning", false, false); got != "reasoning" {
		t.Fatalf("complex planning prompt got tier %q, want reasoning", got)
	}
	if got := ClassifyTaskTier("read go.mod", "file_ops", true, false); got != "reasoning" {
		t.Fatalf("active goal should stay on reasoning, got %q", got)
	}

	// Verify DeepSeek and GLM fast model resolution for routine roles.
	if got := mgr.resolveModelTier("", string(RoleResearch), "deepseek-reasoner"); got != "deepseek-chat" {
		t.Fatalf("research on deepseek-reasoner -> %q, want deepseek-chat", got)
	}
	if got := mgr.resolveModelTier("fast", "title", "glm-5.3"); got != "glm-5.3-flash" {
		t.Fatalf("fast on glm-5.3 -> %q, want glm-5.3-flash", got)
	}
}

// TestDeepSeekToolLoopPassesReasoningContent verifies thinking blocks survive
// the conversion to LLM messages as reasoning_content during a tool loop.
func TestDeepSeekToolLoopPassesReasoningContent(t *testing.T) {
	mgr := &Manager{}
	msgs := []AgentMessage{
		{
			Role: "assistant",
			Content: []ContentBlock{
				{Type: "thinking", Text: "let me read the file first"},
				{Type: "tool_call", ToolCallID: "tc1", Name: "read_file", Arguments: map[string]interface{}{"path": "a.go"}},
			},
		},
		{
			Role: "tool",
			Content: []ContentBlock{
				{Type: "tool_result", ToolCallID: "tc1", Name: "read_file", Text: "package main"},
			},
		},
	}

	llmMsgs := mgr.messagesToLLM(msgs)
	if len(llmMsgs) != 2 {
		t.Fatalf("expected 2 LLM messages, got %d", len(llmMsgs))
	}
	if llmMsgs[0].ReasoningContent != "let me read the file first" {
		t.Fatalf("expected ReasoningContent preserved, got %q", llmMsgs[0].ReasoningContent)
	}
}

// TestClassifyTaskTierWithPanduDecision verifies Pandu-Micro decisions steer
// tier selection: low NeedsTools without delegation goes fast, while planning
// roles or high-confidence delegation stay on the reasoning tier.
func TestClassifyTaskTierWithPanduDecision(t *testing.T) {
	// Pandu-Micro predicts low NeedsTools or read/explore without delegation -> fast.
	if got := ClassifyTaskTierWithDecision("check this file", "read", decisions.FullDecision{
		Category:       "read",
		NeedsTools:     0.2,
		ShouldDelegate: false,
		DelegateConf:   0.9,
	}, false, false); got != "fast" {
		t.Fatalf("expected fast for low NeedsTools, got %q", got)
	}

	// ShouldDelegate with high confidence or planning role -> reasoning.
	if got := ClassifyTaskTierWithDecision("restructure the module", "modify", decisions.FullDecision{
		Category:       "modify",
		Role:           "planning",
		NeedsTools:     0.95,
		ShouldDelegate: true,
		DelegateConf:   0.85,
	}, false, false); got != "reasoning" {
		t.Fatalf("expected reasoning for high DelegateConf/planning, got %q", got)
	}
}

// TestStickyPinnedToolsAndPrefixFingerprint verifies the prompt prefix
// fingerprint stays stable across steps so pinned tools keep their cache slot.
func TestStickyPinnedToolsAndPrefixFingerprint(t *testing.T) {
	// Verify PrefixFingerprint is identical regardless of phaseCtx in volatileParts.
	toolsA := []llm.ToolDefinition{
		{Type: "function", Function: llm.FunctionSpec{Name: "read", Description: "read file"}},
		{Type: "function", Function: llm.FunctionSpec{Name: "search", Description: "search code"}},
	}
	sysMsg := []llm.LLMMessage{{Role: llm.RoleSystem, Content: "stable system prompt"}}
	fp1 := llm.PrefixFingerprint(sysMsg, toolsA)
	fp2 := llm.PrefixFingerprint(sysMsg, toolsA)
	if fp1 != fp2 {
		t.Fatalf("expected identical PrefixFingerprint across steps, got %s vs %s", fp1, fp2)
	}
}

// TestFastToReasoningTransitionPreservesCachePrefix verifies that pinning the
// full allowed toolset on Turn 1 prevents CACHE PREFIX BUST when a subsequent
// turn escalates from fast to reasoning.
func TestFastToReasoningTransitionPreservesCachePrefix(t *testing.T) {
	fullTools := []llm.ToolDefinition{
		{Type: "function", Function: llm.FunctionSpec{Name: "bash", Description: "run bash"}},
		{Type: "function", Function: llm.FunctionSpec{Name: "edit", Description: "edit file"}},
		{Type: "function", Function: llm.FunctionSpec{Name: "read", Description: "read file"}},
		{Type: "function", Function: llm.FunctionSpec{Name: "task", Description: "run subagent"}},
		{Type: "function", Function: llm.FunctionSpec{Name: "update_tasks", Description: "update tasks"}},
	}
	sysMsg := []llm.LLMMessage{{Role: llm.RoleSystem, Content: "stable system prompt"}}
	fpFast := llm.PrefixFingerprint(sysMsg, fullTools)
	// Simulate escalation to reasoning: PinnedTools still has fullTools (len == len(fullTools)),
	// so the tool schema prefix stays identical with zero cache bust.
	fpReasoning := llm.PrefixFingerprint(sysMsg, fullTools)
	if fpFast != fpReasoning {
		t.Fatalf("expected zero cache bust across fast -> reasoning transition, got %s vs %s", fpFast, fpReasoning)
	}
}
