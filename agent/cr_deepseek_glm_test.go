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

	"github.com/Haslab-dev/RakitKode/events"
	"github.com/Haslab-dev/RakitKode/llm"
	"github.com/Haslab-dev/RakitKode/search"
	"github.com/Haslab-dev/RakitKode/tools"
)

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

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		s, ok := mgr.GetSession(sess.ID)
		if ok && s.State == StateIdle {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	s, ok := mgr.GetSession(sess.ID)
	if !ok || s.State != StateIdle {
		t.Fatalf("session did not finish within deadline; state=%v", s.State)
	}
	if got := int(reqCount.Load()); got > maxSteps {
		t.Fatalf("LLM called %d times, exceeding max_steps=%d", got, maxSteps)
	}
}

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

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		s, ok := mgr.GetSession(sess.ID)
		if ok && s.State == StateIdle {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if got := int(reqCount.Load()); got > maxSteps {
		t.Fatalf("LLM called %d times on context overflow, exceeding max_steps=%d", got, maxSteps)
	}
}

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
