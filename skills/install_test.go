package skills

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestResolveSkillURL(t *testing.T) {
	raw, hint := resolveSkillURL("https://github.com/acme/repo/tree/main/skills/go-tdd")
	if raw != "https://raw.githubusercontent.com/acme/repo/main/skills/go-tdd/SKILL.md" {
		t.Fatalf("unexpected raw url: %s", raw)
	}
	if hint != "go-tdd" {
		t.Fatalf("expected hint go-tdd, got %q", hint)
	}

	raw2, _ := resolveSkillURL("https://github.com/acme/repo/blob/main/SKILL.md")
	if raw2 != "https://raw.githubusercontent.com/acme/repo/main/SKILL.md" {
		t.Fatalf("unexpected blob raw url: %s", raw2)
	}
}

func TestInstallFromSource_LocalAndHTTP(t *testing.T) {
	globalDir := t.TempDir()
	wsDir := t.TempDir()
	mgr := NewManager(globalDir)
	mgr.SetWorkspace(wsDir)

	// 1. Local directory
	srcDir := t.TempDir()
	skillDir := filepath.Join(srcDir, "my-helper")
	if err := os.MkdirAll(skillDir, 0755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: my-helper\ndescription: Helps with Go tests\n---\n\nAlways run go test."
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(md), 0644); err != nil {
		t.Fatal(err)
	}

	sk, err := mgr.InstallFromSource(context.Background(), skillDir, "workspace", wsDir)
	if err != nil {
		t.Fatalf("local install failed: %v", err)
	}
	if sk.Name != "my-helper" || sk.Description != "Helps with Go tests" {
		t.Fatalf("unexpected skill: %+v", sk)
	}

	// 2. HTTP URL
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("---\nname: remote-skill\ndescription: From HTTP\n---\n\nRemote body."))
	}))
	defer srv.Close()

	sk2, err := mgr.InstallFromSource(context.Background(), srv.URL+"/remote-skill/SKILL.md", "global", wsDir)
	if err != nil {
		t.Fatalf("http install failed: %v", err)
	}
	if sk2.Name != "remote-skill" {
		t.Fatalf("expected remote-skill, got %q", sk2.Name)
	}
}
