package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/Haslab-dev/RakitKode/events"
)

func TestTurnTPSCalculationAndRender(t *testing.T) {
	m := resize(newTestModel(t), 120, 30)
	m.turnStart = time.Now().Add(-2 * time.Second)
	m.turnStartTokensOut = 100
	m.tokensOut = 300 // +200 tokens over ~2s => ~100.0 tok/s

	m.handleBusEvent(busEv(events.AgentTurnEnd, map[string]any{}).ev)

	if m.lastTurnTPS <= 0 {
		t.Fatalf("expected positive lastTurnTPS, got %v", m.lastTurnTPS)
	}
	act := stripAnsi(m.activityLine())
	if !strings.Contains(act, "tok/s") {
		t.Fatalf("expected activityLine to include tok/s, got %q", act)
	}
	foundFooter := false
	for _, b := range m.transcript {
		if strings.Contains(stripAnsi(b.content), "tok/s") {
			foundFooter = true
			break
		}
	}
	if !foundFooter {
		t.Fatal("expected transcript turn footer to include tok/s")
	}
}
