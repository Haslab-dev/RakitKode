package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIsZAICodingPlan(t *testing.T) {
	if !IsZAICodingPlan("https://api.z.ai/api/coding/paas/v4", "Custom") {
		t.Fatal("expected api.z.ai to be detected")
	}
	if !IsZAICodingPlan("https://open.bigmodel.cn/api/paas/v4", "Custom") {
		t.Fatal("expected bigmodel.cn to be detected")
	}
	if !IsZAICodingPlan("https://proxy.local/v1", "Z.AI GLM Coding Plan") {
		t.Fatal("expected Z.AI provider name to be detected")
	}
	if IsZAICodingPlan("https://api.openai.com/v1", "OpenAI") {
		t.Fatal("did not expect OpenAI to be detected as Z.AI")
	}
}

func TestFetchZAIQuotaFromURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-zai" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{
			"code": 200,
			"data": {
				"level": "pro",
				"limits": [
					{"type": "TOKENS_LIMIT", "unit": 3, "number": 5, "percentage": 18.5},
					{"type": "TOKENS_LIMIT", "unit": 6, "number": 1, "percentage": 7.0},
					{"type": "TIME_LIMIT", "unit": 5, "number": 1, "percentage": 4.0}
				]
			}
		}`))
	}))
	defer srv.Close()

	st, err := fetchZAIQuotaFromURL(context.Background(), srv.URL, "sk-zai")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !st.Available || st.Level != "pro" || st.FiveHourPct != 18.5 || st.WeeklyPct != 7.0 || st.TimeLimitPct != 4.0 {
		t.Fatalf("unexpected quota status: %+v", st)
	}
}
