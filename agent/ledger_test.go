package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunLedgerTotalsAndBudget(t *testing.T) {
	l := NewRunLedger(0.05)
	if l.Exhausted() {
		t.Fatal("fresh ledger should not be exhausted")
	}
	l.Add(1000, 200, 500, 0.03)
	if l.Exhausted() {
		t.Fatal("0.03 < 0.05 should not be exhausted")
	}
	l.Add(1000, 200, 0, 0.03)
	if !l.Exhausted() {
		t.Fatal("0.06 >= 0.05 should be exhausted")
	}
	tot := l.Totals()
	if tot.PromptTokens != 2000 || tot.CompletionTokens != 400 || tot.CachedTokens != 500 {
		t.Fatalf("unexpected totals: %+v", tot)
	}
}

func TestEmitOTelSpan(t *testing.T) {
	p := filepath.Join(t.TempDir(), "otel.jsonl")
	t.Setenv("RAKIT_OTEL_FILE", p)
	EmitOTelSpan(OTelSpan{
		SessionID:  "s1",
		Name:       "agent.turn",
		StartTime:  time.Now(),
		DurationMs: 42,
	})
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"name":"agent.turn"`) {
		t.Fatalf("unexpected otel output: %s", string(data))
	}
}
