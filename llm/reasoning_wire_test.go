package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestReasoningEffortReachesProviderWire proves the stored effort reaches the
// provider request as the correct native field, by capturing the body the
// client actually sends through the real Chat path.
func TestReasoningEffortReachesProviderWire(t *testing.T) {
	cases := []struct {
		name, model, effort, wantField string
		wantValue                      interface{}
	}{
		{"glm sends thinking+reasoning_effort", "glm-4.7", "high", "reasoning_effort", "high"},
		{"deepseek sends thinking+reasoning_effort", "deepseek-v4-pro", "high", "reasoning_effort", "high"},
		{"qwen sends enable_thinking", "qwen3.5-plus", "low", "enable_thinking", true},
		{"openai sends reasoning_effort", "gpt-5", "minimal", "reasoning_effort", "minimal"},
		{"doubao sends thinking+reasoning_effort", "doubao-seed-1-6", "high", "reasoning_effort", "high"},
		{"minimax sends reasoning_effort", "minimax-m2.5", "high", "reasoning_effort", "high"},
		{"mistral sends reasoning_effort", "mistral-large-2411", "high", "reasoning_effort", "high"},
		{"mimo on sends thinking enabled", "mimo-v2-6-flash", "high", "thinking", map[string]interface{}{"type": "enabled"}},
		{"ling on sends chat_template_kwargs", "ling-flash-2.0", "medium", "chat_template_kwargs", map[string]interface{}{"enable_thinking": true}},
		{"kimi on sends chat_template_kwargs", "kimi-k2.6", "low", "chat_template_kwargs", map[string]interface{}{"thinking": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]interface{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(body, &got)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
			}))
			defer srv.Close()

			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, "providers_config.json"), []byte(`[{
				"id":"p1","name":"t","api_key":"k","base_url":"`+srv.URL+`","enabled":true,
				"available_models":["`+tc.model+`"]}]`), 0o600)

			c := NewLLMClient(dir)
			c.SetActiveModel("p1", tc.model)
			c.ResolveReasoningEffort(tc.effort)
			_, _ = c.Chat(context.Background(), []LLMMessage{{Role: RoleUser, Content: "hi"}}, nil)

			v, ok := got[tc.wantField]
			if !ok {
				t.Fatalf("%s not sent; body=%v", tc.wantField, got)
			}
			if !reflect.DeepEqual(v, tc.wantValue) {
				t.Fatalf("%s = %v, want %v", tc.wantField, v, tc.wantValue)
			}
		})
	}
}

// TestUnsetEffortSendsNoReasoningField guards the "provider default" path:
// users who never touched the selector must not have thinking disabled.
func TestUnsetEffortSendsNoReasoningField(t *testing.T) {
	var got map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer srv.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "providers_config.json"), []byte(`[{"id":"p1","name":"t","api_key":"k","base_url":"`+srv.URL+`","enabled":true,"available_models":["glm-4.7"]}]`), 0o600)
	c := NewLLMClient(dir)
	c.SetActiveModel("p1", "glm-4.7")
	_, _ = c.Chat(context.Background(), []LLMMessage{{Role: RoleUser, Content: "hi"}}, nil)
	for _, k := range reasoningParamKeys {
		if _, ok := got[k]; ok {
			t.Fatalf("unset effort must send no reasoning field; sent %s=%v", k, got[k])
		}
	}
}
