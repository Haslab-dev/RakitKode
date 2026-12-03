package agent

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Haslab-dev/RakitKode/events"
	"github.com/Haslab-dev/RakitKode/llm"
	"github.com/Haslab-dev/RakitKode/mcp"
	"github.com/Haslab-dev/RakitKode/plugins"
	"github.com/Haslab-dev/RakitKode/search"
	"github.com/Haslab-dev/RakitKode/skills"
	"github.com/Haslab-dev/RakitKode/tools"
)

// TestIsProviderUnavailableError pins which errors mean "this model/provider
// is unusable", so a failed sub-agent is reported UNAVAILABLE, never done.
func TestIsProviderUnavailableError(t *testing.T) {
	yes := []string{
		`api error (status 401): {"error":{"code":"authentication_error","message":"Invalid Anthropic API Key"}}`,
		`api error (status 400): {"error":{"code":"1211","message":"Unknown Model, please check the model code."}}`,
		"api error (status 403): forbidden",
		"api error (status 404): model not found",
		"no llm provider configured",
		// Real-world case seen live: Kenari returns 402 insufficient_balance.
		`api error (status 402): {"error":{"code":"insufficient_balance","message":"insufficient balance: available Rp 0"}}`,
	}
	no := []string{"", "tool execution failed: exit status 1", "context deadline exceeded", "user cancelled"}
	for _, e := range yes {
		if !IsProviderUnavailableError(e) {
			t.Errorf("should be unavailable: %q", e)
		}
	}
	for _, e := range no {
		if IsProviderUnavailableError(e) {
			t.Errorf("should NOT be unavailable: %q", e)
		}
	}
}

func newUnavailableTestManager(t *testing.T) (*Manager, *Session) {
	t.Helper()
	mgr := &Manager{
		sessions:      map[string]*Session{},
		subagentNotes: map[string][]SubagentNotification{},
	}
	return mgr, nil
}

// TestProviderErrorLeavesSessionUnavailable checks the state transition the
// UI keys off: a provider error must NOT leave the session looking idle/done.
func TestProviderErrorLeavesSessionUnavailable(t *testing.T) {
	m, _ := newUnavailableTestManager(t)
	sess := &Session{ID: "s1", State: StateThinking, Messages: []AgentMessage{}}
	m.sessions[sess.ID] = sess
	m.finishTurn(sess.ID, `api error (status 400): {"error":{"code":"1211","message":"Unknown Model"}}`)
	if sess.State != StateUnavailable {
		t.Fatalf("state = %q, want unavailable", sess.State)
	}
	if sess.TurnError == "" {
		t.Fatal("TurnError should carry the provider error")
	}
	// A normal completion clears it again.
	sess.State = StateThinking
	m.finishTurn(sess.ID, "")
	if sess.State != StateIdle || sess.TurnError != "" {
		t.Fatalf("after success state=%q err=%q, want idle and empty", sess.State, sess.TurnError)
	}
}

// TestWaitSubagentReportsUnavailable verifies the waiter returns
// status "unavailable" (not "completed") for a session in that state.
func TestWaitSubagentReportsUnavailable(t *testing.T) {
	m, _ := newUnavailableTestManager(t)
	sess := &Session{ID: "sub1", State: StateUnavailable, TurnError: "api error (status 400): unknown model"}
	m.sessions[sess.ID] = sess
	res, err := m.WaitSubagent(t.Context(), "sub1", 0)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if res["status"] != "unavailable" {
		t.Fatalf("status = %v, want unavailable (full=%v)", res["status"], res)
	}
	if msg, _ := res["message"].(string); msg == "" {
		t.Fatal("waiter should explain the sub-agent did not complete")
	}
}

// TestSubagentUnavailableEndToEnd drives a real sub-agent turn against a
// provider that rejects the model (the real-world "1211 Unknown Model" case)
// and asserts the waiter reports it as unavailable, never completed.
func TestSubagentUnavailableEndToEnd(t *testing.T) {
	reject := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"1211","message":"Unknown Model, please check the model code."}}`))
	}))
	defer reject.Close()

	dir := t.TempDir()
	cfg := `[{"id":"p1","name":"reject","api_key":"k","base_url":"` + reject.URL + `","enabled":true,"available_models":["gemini-4-hydrogen-xhigh"]}]`
	if err := os.WriteFile(filepath.Join(dir, "providers_config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	client := llm.NewLLMClient(dir)
	client.SetActiveModel("p1", "gemini-4-hydrogen-xhigh")

	bus := events.NewBus()
	mgr := NewManagerWithOptions(ManagerOptions{
		LLMClient:    client,
		ToolRegistry: tools.NewRegistry(search.NewSearchManager()),
		Skills:       skills.NewManager(""),
		Plugins:      plugins.NewManager(dir, bus),
		MCP:          mcp.NewManager(dir),
		Bus:          bus,
		DataDir:      dir,
	})

	root, err := mgr.CreateSession("root", RoleCoding, t.TempDir())
	if err != nil {
		t.Fatalf("create root session: %v", err)
	}
	bridge := &sessionBridge{m: mgr, sessionID: root.ID}
	subID, err := bridge.SpawnSubagent("research the docs", "coding")
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	res, err := mgr.WaitSubagent(t.Context(), subID, 20*time.Second)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if res["status"] != "unavailable" {
		t.Fatalf("status = %v, want unavailable (full=%v)", res["status"], res)
	}
}
