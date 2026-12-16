package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// OAuthToken stores an MCP OAuth 2.1 access/refresh token pair.
type OAuthToken struct {
	ServerURL     string    `json:"server_url"`
	AccessToken   string    `json:"access_token"`
	RefreshToken  string    `json:"refresh_token,omitempty"`
	TokenType     string    `json:"token_type,omitempty"`
	ClientID      string    `json:"client_id,omitempty"`
	ClientSecret  string    `json:"client_secret,omitempty"`
	TokenEndpoint string    `json:"token_endpoint,omitempty"`
	ExpiresAt     time.Time `json:"expires_at,omitempty"`
}

type oauthMetadata struct {
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	RegistrationEndpoint              string   `json:"registration_endpoint"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	ScopesSupported                   []string `json:"scopes_supported"`
	DiscoveredScope                   string   `json:"-"`
}

func (m *Manager) oauthStorePath() string {
	return filepath.Join(filepath.Dir(m.storePath), "mcp_oauth.json")
}

func (m *Manager) loadOAuthTokens() map[string]OAuthToken {
	out := map[string]OAuthToken{}
	raw, err := os.ReadFile(m.oauthStorePath())
	if err != nil {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

func (m *Manager) saveOAuthToken(key string, tok OAuthToken) error {
	tokens := m.loadOAuthTokens()
	tokens[normalizeOAuthKey(key)] = tok
	raw, err := json.MarshalIndent(tokens, "", "  ")
	if err != nil {
		return err
	}
	_ = os.MkdirAll(filepath.Dir(m.oauthStorePath()), 0o755)
	return os.WriteFile(m.oauthStorePath(), raw, 0o600)
}

func normalizeOAuthKey(s string) string {
	return strings.TrimRight(strings.TrimSpace(strings.ToLower(s)), "/")
}

// resolveBearerToken checks local RakitKode OAuth storage (refreshing if needed)
// and OpenCode's mcp-auth.json token cache for a matching remote server.
func (m *Manager) resolveBearerToken(ctx context.Context, cfg ServerConfig) string {
	if cfg.URL == "" {
		return ""
	}
	urlKey := normalizeOAuthKey(cfg.URL)
	nameKey := normalizeOAuthKey(cfg.Name)

	tokens := m.loadOAuthTokens()
	for _, k := range []string{urlKey, nameKey} {
		if tok, ok := tokens[k]; ok && tok.AccessToken != "" {
			if tok.ExpiresAt.IsZero() || time.Now().Add(30*time.Second).Before(tok.ExpiresAt) {
				return tok.AccessToken
			}
			if tok.RefreshToken != "" && tok.TokenEndpoint != "" {
				if refreshed, err := refreshOAuthToken(ctx, tok); err == nil && refreshed.AccessToken != "" {
					_ = m.saveOAuthToken(k, refreshed)
					return refreshed.AccessToken
				}
			}
		}
	}

	// Fallback: reuse valid OpenCode OAuth token if present (~/.local/share/opencode/mcp-auth.json)
	if home, err := os.UserHomeDir(); err == nil {
		if tok := readOpenCodeOAuthToken(filepath.Join(home, ".local", "share", "opencode", "mcp-auth.json"), cfg.Name, cfg.URL); tok != "" {
			return tok
		}
	}
	return ""
}

func readOpenCodeOAuthToken(path, serverName, serverURL string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var doc map[string]struct {
		ServerURL string `json:"serverUrl"`
		Tokens    struct {
			AccessToken string `json:"access_token"`
			ExpiresAt   int64  `json:"expires_at"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ""
	}
	wantURL := normalizeOAuthKey(serverURL)
	wantName := normalizeOAuthKey(serverName)
	for k, entry := range doc {
		if normalizeOAuthKey(entry.ServerURL) == wantURL || normalizeOAuthKey(k) == wantName {
			if entry.Tokens.AccessToken != "" {
				if entry.Tokens.ExpiresAt == 0 || time.Now().Unix() < entry.Tokens.ExpiresAt-30 {
					return entry.Tokens.AccessToken
				}
			}
		}
	}
	return ""
}

// AuthenticateServer runs an interactive MCP OAuth 2.1 PKCE browser login flow
// for a remote HTTP/SSE MCP server, stores the token, and reconnects.
func (m *Manager) AuthenticateServer(ctx context.Context, serverName string, onURL func(authURL string)) error {
	m.mu.RLock()
	cfg, ok := m.servers[serverName]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("mcp server %q not found", serverName)
	}
	if strings.TrimSpace(cfg.URL) == "" {
		return fmt.Errorf("mcp server %q is not a remote HTTP server", serverName)
	}

	meta, err := discoverMCPOAuthMetadata(ctx, cfg.URL)
	if err != nil {
		return fmt.Errorf("oauth discovery for %s: %w", serverName, err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("oauth callback listener: %w", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/callback", port)

	clientID := ""
	clientSecret := ""
	if meta.RegistrationEndpoint != "" {
		regID, regSecret, regErr := registerPKCEClient(ctx, meta, redirectURI)
		if regErr != nil {
			return fmt.Errorf("oauth client registration for %s: %w", serverName, regErr)
		}
		clientID = regID
		clientSecret = regSecret
	} else {
		clientID = cfg.Env["OAUTH_CLIENT_ID"]
		clientSecret = cfg.Env["OAUTH_CLIENT_SECRET"]
		if clientID == "" {
			return fmt.Errorf("server %s does not advertise registration_endpoint; set OAUTH_CLIENT_ID in server env", serverName)
		}
	}

	verifier, challenge, err := generatePKCE()
	if err != nil {
		return err
	}
	state, err := randomURLToken(16)
	if err != nil {
		return err
	}

	codeCh := make(chan string, 1)
	errCh := make(chan error, 1)
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/callback" {
				http.NotFound(w, r)
				return
			}
			q := r.URL.Query()
			if errParam := q.Get("error"); errParam != "" {
				desc := q.Get("error_description")
				http.Error(w, "OAuth error: "+errParam+" "+desc, http.StatusBadRequest)
				select {
				case errCh <- fmt.Errorf("oauth denied: %s %s", errParam, desc):
				default:
				}
				return
			}
			if q.Get("state") != state {
				http.Error(w, "Invalid OAuth state", http.StatusBadRequest)
				return
			}
			code := q.Get("code")
			if code == "" {
				http.Error(w, "Missing authorization code", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, "<html><body><h2>RakitKode MCP OAuth Complete</h2><p>You can close this tab and return to your terminal.</p></body></html>")
			select {
			case codeCh <- code:
			default:
			}
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Shutdown(context.Background()) }()

	u, err := url.Parse(meta.AuthorizationEndpoint)
	if err != nil {
		return err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	if scope := meta.effectiveScope(); scope != "" {
		q.Set("scope", scope)
	}
	u.RawQuery = q.Encode()
	authURL := u.String()

	if onURL != nil {
		onURL(authURL)
	}
	_ = openBrowserURL(authURL)

	var code string
	select {
	case code = <-codeCh:
	case e := <-errCh:
		return e
	case <-ctx.Done():
		return fmt.Errorf("oauth login timed out or cancelled: %w", ctx.Err())
	}

	tok, err := exchangeOAuthCode(ctx, meta.TokenEndpoint, clientID, clientSecret, code, redirectURI, verifier, cfg.URL)
	if err != nil {
		return err
	}
	if err := m.saveOAuthToken(cfg.URL, tok); err != nil {
		return err
	}
	return nil
}

var (
	resourceMetaRe = regexp.MustCompile(`resource_metadata="([^"]+)"`)
	scopeHeaderRe  = regexp.MustCompile(`scope="([^"]+)"`)
)

func (m oauthMetadata) effectiveScope() string {
	if m.DiscoveredScope != "" {
		return m.DiscoveredScope
	}
	if len(m.ScopesSupported) > 0 {
		return strings.Join(m.ScopesSupported, " ")
	}
	return ""
}

func (m oauthMetadata) preferredAuthMethod() string {
	if len(m.TokenEndpointAuthMethodsSupported) == 0 {
		return "none"
	}
	for _, method := range m.TokenEndpointAuthMethodsSupported {
		if method == "none" {
			return "none"
		}
	}
	for _, method := range m.TokenEndpointAuthMethodsSupported {
		if method == "client_secret_post" {
			return "client_secret_post"
		}
	}
	return m.TokenEndpointAuthMethodsSupported[0]
}

func discoverMCPOAuthMetadata(ctx context.Context, serverURL string) (oauthMetadata, error) {
	httpClient := &http.Client{Timeout: 12 * time.Second}
	parsed, err := url.Parse(serverURL)
	if err != nil {
		return oauthMetadata{}, err
	}
	origin := parsed.Scheme + "://" + parsed.Host

	// 1. Probe MCP endpoint for WWW-Authenticate resource_metadata & scope
	var resourceMetaURL, headerScope string
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, serverURL, bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`)))
	req.Header.Set("Content-Type", "application/json")
	if resp, err := httpClient.Do(req); err == nil {
		resp.Body.Close()
		if wa := resp.Header.Get("WWW-Authenticate"); wa != "" {
			if m := resourceMetaRe.FindStringSubmatch(wa); len(m) > 1 {
				resourceMetaURL = m[1]
			}
			if m := scopeHeaderRe.FindStringSubmatch(wa); len(m) > 1 {
				headerScope = m[1]
			}
		}
	}
	if resourceMetaURL == "" {
		resourceMetaURL = origin + "/.well-known/oauth-protected-resource"
	}

	authServer := origin
	if prReq, err := http.NewRequestWithContext(ctx, http.MethodGet, resourceMetaURL, nil); err == nil {
		if prResp, err := httpClient.Do(prReq); err == nil {
			defer prResp.Body.Close()
			if prResp.StatusCode == http.StatusOK {
				var pr struct {
					AuthorizationServers []string `json:"authorization_servers"`
					ScopesSupported      []string `json:"scopes_supported"`
				}
				if json.NewDecoder(prResp.Body).Decode(&pr) == nil {
					if len(pr.AuthorizationServers) > 0 {
						authServer = strings.TrimRight(pr.AuthorizationServers[0], "/")
					}
					if headerScope == "" && len(pr.ScopesSupported) > 0 {
						headerScope = strings.Join(pr.ScopesSupported, " ")
					}
				}
			}
		}
	}

	// 2. Fetch Authorization Server Metadata
	for _, metaURL := range []string{
		authServer + "/.well-known/oauth-authorization-server",
		origin + "/.well-known/oauth-authorization-server",
		authServer + "/.well-known/openid-configuration",
	} {
		asReq, err := http.NewRequestWithContext(ctx, http.MethodGet, metaURL, nil)
		if err != nil {
			continue
		}
		asResp, err := httpClient.Do(asReq)
		if err != nil {
			continue
		}
		var meta oauthMetadata
		decErr := json.NewDecoder(asResp.Body).Decode(&meta)
		asResp.Body.Close()
		if asResp.StatusCode == http.StatusOK && decErr == nil && meta.AuthorizationEndpoint != "" && meta.TokenEndpoint != "" {
			meta.DiscoveredScope = headerScope
			return meta, nil
		}
	}
	return oauthMetadata{}, fmt.Errorf("could not discover OAuth 2.1 metadata at %s", serverURL)
}

func registerPKCEClient(ctx context.Context, meta oauthMetadata, redirectURI string) (string, string, error) {
	body := map[string]any{
		"client_name":                "RakitKode",
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": meta.preferredAuthMethod(),
	}
	if scope := meta.effectiveScope(); scope != "" {
		body["scope"] = scope
	}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, meta.RegistrationEndpoint, bytes.NewReader(payload))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 12 * time.Second}).Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", "", fmt.Errorf("dynamic registration status %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var res struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return "", "", err
	}
	if res.ClientID == "" {
		return "", "", fmt.Errorf("empty client_id in dynamic registration response")
	}
	return res.ClientID, res.ClientSecret, nil
}

func exchangeOAuthCode(ctx context.Context, tokenEndpoint, clientID, clientSecret, code, redirectURI, verifier, serverURL string) (OAuthToken, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
	}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return OAuthToken{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return OAuthToken{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return OAuthToken{}, fmt.Errorf("token exchange failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var raw struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return OAuthToken{}, err
	}
	if raw.AccessToken == "" {
		return OAuthToken{}, fmt.Errorf("empty access_token in OAuth response")
	}
	var exp time.Time
	if raw.ExpiresIn > 0 {
		exp = time.Now().Add(time.Duration(raw.ExpiresIn) * time.Second)
	}
	return OAuthToken{
		ServerURL:     serverURL,
		AccessToken:   raw.AccessToken,
		RefreshToken:  raw.RefreshToken,
		TokenType:     raw.TokenType,
		ClientID:      clientID,
		ClientSecret:  clientSecret,
		TokenEndpoint: tokenEndpoint,
		ExpiresAt:     exp,
	}, nil
}

func refreshOAuthToken(ctx context.Context, cur OAuthToken) (OAuthToken, error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {cur.RefreshToken},
	}
	if cur.ClientID != "" {
		form.Set("client_id", cur.ClientID)
	}
	if cur.ClientSecret != "" {
		form.Set("client_secret", cur.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cur.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return OAuthToken{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := (&http.Client{Timeout: 12 * time.Second}).Do(req)
	if err != nil {
		return OAuthToken{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return OAuthToken{}, fmt.Errorf("refresh status %d", resp.StatusCode)
	}
	var raw struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return OAuthToken{}, err
	}
	if raw.AccessToken == "" {
		return OAuthToken{}, fmt.Errorf("empty access_token on refresh")
	}
	next := cur
	next.AccessToken = raw.AccessToken
	if raw.RefreshToken != "" {
		next.RefreshToken = raw.RefreshToken
	}
	if raw.ExpiresIn > 0 {
		next.ExpiresAt = time.Now().Add(time.Duration(raw.ExpiresIn) * time.Second)
	}
	return next, nil
}

func generatePKCE() (verifier, challenge string, err error) {
	verifier, err = randomURLToken(32)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func randomURLToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func openBrowserURL(u string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", u).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
	default:
		return exec.Command("xdg-open", u).Start()
	}
}
