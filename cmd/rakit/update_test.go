package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRunSelfUpdate(t *testing.T) {
	payload := []byte("new-rakit-binary-payload")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	assetName := releaseAssetName(runtime.GOOS, runtime.GOARCH)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/Haslab-dev/RakitKode/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.9.0",
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": srv.URL + "/dl/" + assetName},
					{"name": "checksums.txt", "browser_download_url": srv.URL + "/dl/checksums.txt"},
				},
			})
		case "/dl/" + assetName:
			_, _ = w.Write(payload)
		case "/dl/checksums.txt":
			_, _ = w.Write([]byte(hexSum + "  " + assetName + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	exePath := filepath.Join(dir, "rakit")
	if err := os.WriteFile(exePath, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Check only
	var buf bytes.Buffer
	if err := runSelfUpdate(context.Background(), srv.Client(), srv.URL, defaultReleaseRepo, "v0.8.2", exePath, "", true, false, &buf); err != nil {
		t.Fatalf("checkOnly failed: %v", err)
	}
	if !strings.Contains(buf.String(), "v0.9.0") {
		t.Fatalf("expected v0.9.0 in check output, got %q", buf.String())
	}

	// 2. Real update + SHA256 verify
	buf.Reset()
	if err := runSelfUpdate(context.Background(), srv.Client(), srv.URL, defaultReleaseRepo, "v0.8.2", exePath, "", false, false, &buf); err != nil {
		t.Fatalf("update failed: %v", err)
	}
	got, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("binary not replaced: got %q, want %q", got, payload)
	}

	// 3. Already up to date
	buf.Reset()
	if err := runSelfUpdate(context.Background(), srv.Client(), srv.URL, defaultReleaseRepo, "v0.9.0", exePath, "", false, false, &buf); err != nil {
		t.Fatalf("up-to-date check failed: %v", err)
	}
	if !strings.Contains(buf.String(), "already up to date") {
		t.Fatalf("expected already up to date, got %q", buf.String())
	}
}
