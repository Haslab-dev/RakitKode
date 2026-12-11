package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Haslab-dev/RakitKode/engine"
)

func TestRunOnboardingCreatesActiveProvider(t *testing.T) {
	home := filepath.Join(t.TempDir(), ".rakit")
	// Choose [1] DeepSeek, API key "sk-test-123", default model (empty line)
	input := strings.NewReader("1\nsk-test-123\n\n")
	var out bytes.Buffer

	if err := runOnboarding(home, input, &out); err != nil {
		t.Fatalf("runOnboarding failed: %v", err)
	}
	if !strings.Contains(out.String(), "DeepSeek") {
		t.Fatalf("expected DeepSeek confirmation in output, got %q", out.String())
	}

	eng, err := engine.New(engine.Options{Home: home, Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("engine.New failed: %v", err)
	}
	if !eng.HasProvider() {
		t.Fatalf("expected engine.HasProvider() == true after onboarding")
	}
}
