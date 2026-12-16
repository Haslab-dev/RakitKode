package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOAuthDiscoveryAndOpenCodeTokenReuse(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/mcp":
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+srv.URL+`/.well-known/oauth-protected-resource"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case "/.well-known/oauth-protected-resource":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"authorization_servers": []string{srv.URL},
			})
		case "/.well-known/oauth-authorization-server":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"authorization_endpoint":                srv.URL + "/authorize",
				"token_endpoint":                        srv.URL + "/token",
				"registration_endpoint":                 srv.URL + "/register",
				"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
				"scopes_supported":                      []string{"mcp:connect"},
			})
		case "/register":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"client_id":     "dyn-client-123",
				"client_secret": "dyn-secret-456",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	meta, err := discoverMCPOAuthMetadata(context.Background(), srv.URL+"/v2/mcp")
	if err != nil {
		t.Fatalf("discoverMCPOAuthMetadata failed: %v", err)
	}
	if meta.AuthorizationEndpoint != srv.URL+"/authorize" || meta.TokenEndpoint != srv.URL+"/token" {
		t.Fatalf("unexpected metadata: %+v", meta)
	}
	if meta.preferredAuthMethod() != "client_secret_post" {
		t.Fatalf("expected preferredAuthMethod client_secret_post, got %q", meta.preferredAuthMethod())
	}
	cid, csec, err := registerPKCEClient(context.Background(), meta, "http://127.0.0.1:9999/callback")
	if err != nil || cid != "dyn-client-123" || csec != "dyn-secret-456" {
		t.Fatalf("registerPKCEClient got (%q, %q, %v)", cid, csec, err)
	}

	// Test saving & resolving bearer token from mcp_oauth.json
	mgr := NewManager(t.TempDir())
	if err := mgr.saveOAuthToken(srv.URL+"/v2/mcp", OAuthToken{
		ServerURL:   srv.URL + "/v2/mcp",
		AccessToken: "tok-abc-123",
		ExpiresAt:   time.Now().Add(1 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if got := mgr.resolveBearerToken(context.Background(), ServerConfig{Name: "atlassian", URL: srv.URL + "/v2/mcp"}); got != "tok-abc-123" {
		t.Fatalf("resolveBearerToken got %q, want tok-abc-123", got)
	}

	// Test reading OpenCode mcp-auth.json format
	ocAuth := filepath.Join(t.TempDir(), "mcp-auth.json")
	if err := os.WriteFile(ocAuth, []byte(`{
		"figma-remote": {
			"serverUrl": "https://mcp.figma.com/mcp",
			"tokens": { "access_token": "oc-figma-tok", "expires_at": 4102444800 }
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readOpenCodeOAuthToken(ocAuth, "figma-remote", "https://mcp.figma.com/mcp"); got != "oc-figma-tok" {
		t.Fatalf("readOpenCodeOAuthToken got %q, want oc-figma-tok", got)
	}
}
