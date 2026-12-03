package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestWebFetchBlocksSSRFTargets(t *testing.T) {
	cases := []string{
		"http://127.0.0.1:8080/admin",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/internal",
		"http://localhost:3000",
		"file:///etc/passwd",
	}
	for _, u := range cases {
		_, err := handleWebFetch(context.Background(), map[string]any{"url": u})
		if err == nil {
			t.Fatalf("expected SSRF block for %q, got nil", u)
		}
		if !strings.Contains(err.Error(), "blocked") && !strings.Contains(err.Error(), "unsupported") && !strings.Contains(err.Error(), "invalid URL") {
			t.Fatalf("unexpected error for %q: %v", u, err)
		}
	}
}

func TestParallelMCPWebSearchIsOptInAndFollowsSessionLifecycle(t *testing.T) {
	t.Setenv("RAKIT_SEARCH_BACKENDS", "")
	t.Setenv("RAKIT_SEARCH_BACKEND", "")
	defaults := configuredSearchBackends("")
	if len(defaults) != 1 || defaults[0] != "duckduckgo" {
		t.Fatalf("expected duckduckgo default, got %v", defaults)
	}

	var mu sync.Mutex
	var methods []string
	var deleteSessionID string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			mu.Lock()
			methods = append(methods, "DELETE")
			deleteSessionID = r.Header.Get("Mcp-Session-Id")
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		mu.Lock()
		methods = append(methods, req.Method)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-parallel-1")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-06-18",
					"capabilities":    map[string]any{},
					"serverInfo":      map[string]any{"name": "parallel", "version": "1.0"},
				},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			if got := r.Header.Get("Mcp-Session-Id"); got != "sess-parallel-1" {
				t.Fatalf("expected Mcp-Session-Id sess-parallel-1, got %q", got)
			}
			if got := r.Header.Get("MCP-Protocol-Version"); got != "2025-06-18" {
				t.Fatalf("expected MCP-Protocol-Version 2025-06-18, got %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"structuredContent": map[string]any{
						"results": []map[string]any{
							{
								"url":      "https://go.dev/doc/",
								"title":    "Go Documentation",
								"excerpts": []string{"  Official   Go   docs  "},
							},
							{
								"url":   "javascript:alert(1)",
								"title": "Unsafe URL should be filtered",
							},
						},
					},
				},
			})
		}
	}))
	defer srv.Close()

	prev := parallelEndpointOverride
	parallelEndpointOverride = srv.URL
	defer func() { parallelEndpointOverride = prev }()

	res, err := handleWebSearch(context.Background(), map[string]any{
		"query":   "golang docs",
		"backend": "parallel",
	})
	if err != nil {
		t.Fatalf("handleWebSearch failed: %v", err)
	}
	out := res.(map[string]any)
	results := out["results"].([]SearchResultItem)
	if len(results) != 1 {
		t.Fatalf("expected 1 filtered result, got %d (%+v)", len(results), results)
	}
	if results[0].Title != "Go Documentation" || results[0].URL != "https://go.dev/doc/" || results[0].Snippet != "Official Go docs" {
		t.Fatalf("unexpected result: %+v", results[0])
	}

	wantMethods := []string{"initialize", "notifications/initialized", "tools/call", "DELETE"}
	if len(methods) != len(wantMethods) {
		t.Fatalf("methods = %v, want %v", methods, wantMethods)
	}
	for i, m := range wantMethods {
		if methods[i] != m {
			t.Fatalf("methods[%d] = %q, want %q", i, methods[i], m)
		}
	}
	if deleteSessionID != "sess-parallel-1" {
		t.Fatalf("DELETE Mcp-Session-Id = %q, want sess-parallel-1", deleteSessionID)
	}
}

func TestExaAndFirecrawlMCPBackends(t *testing.T) {
	t.Setenv("EXA_API_KEY", "exa-test-key")
	t.Setenv("FIRECRAWL_API_KEY", "fc-test-key")

	newMockMCP := func(wantTool, wantAuthHeader string, resultBody map[string]any) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			var req struct {
				ID     any            `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			switch req.Method {
			case "initialize":
				w.Header().Set("Mcp-Session-Id", "sess-1")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"protocolVersion": "2025-06-18"},
				})
			case "notifications/initialized":
				w.WriteHeader(http.StatusAccepted)
			case "tools/call":
				if got := req.Params["name"]; got != wantTool {
					t.Fatalf("tool name = %v, want %q", got, wantTool)
				}
				if got := r.Header.Get("Authorization"); got != wantAuthHeader {
					t.Fatalf("Authorization = %q, want %q", got, wantAuthHeader)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  resultBody,
				})
			}
		}))
	}

	exaSrv := newMockMCP("web_search_exa", "Bearer exa-test-key", map[string]any{
		"content": []map[string]any{{
			"type": "text",
			"text": `{"results":[{"url":"https://exa.ai/docs","title":"Exa Docs","text":"Neural search"}]}`,
		}},
	})
	defer exaSrv.Close()
	prevExa := exaEndpointOverride
	exaEndpointOverride = exaSrv.URL
	defer func() { exaEndpointOverride = prevExa }()

	exaRes, err := handleWebSearch(context.Background(), map[string]any{"query": "exa mcp", "backend": "exa"})
	if err != nil {
		t.Fatalf("exa search failed: %v", err)
	}
	exaItems := exaRes.(map[string]any)["results"].([]SearchResultItem)
	if len(exaItems) != 1 || exaItems[0].Title != "Exa Docs" {
		t.Fatalf("unexpected exa results: %+v", exaItems)
	}

	fcSrv := newMockMCP("firecrawl_search", "Bearer fc-test-key", map[string]any{
		"structuredContent": map[string]any{
			"results": []map[string]any{{
				"url":         "https://docs.firecrawl.dev",
				"title":       "Firecrawl Docs",
				"description": "Crawl and scrape",
			}},
		},
	})
	defer fcSrv.Close()
	prevFC := firecrawlEndpointOverride
	firecrawlEndpointOverride = fcSrv.URL
	defer func() { firecrawlEndpointOverride = prevFC }()

	fcRes, err := handleWebSearch(context.Background(), map[string]any{"query": "firecrawl", "backend": "firecrawl"})
	if err != nil {
		t.Fatalf("firecrawl search failed: %v", err)
	}
	fcItems := fcRes.(map[string]any)["results"].([]SearchResultItem)
	if len(fcItems) != 1 || fcItems[0].Title != "Firecrawl Docs" || fcItems[0].Snippet != "Crawl and scrape" {
		t.Fatalf("unexpected firecrawl results: %+v", fcItems)
	}
}
