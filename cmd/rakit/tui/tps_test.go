package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/Haslab-dev/RakitKode/events"
)

func TestTurnTPSCalculationAndRender(t *testing.T) {
	m := resize(newTestModel(t), 120, 30)
	m.turnStart = time.Now().Add(-5 * time.Second) // includes TTFT/approval wait
	m.turnGenDuration = 500 * time.Millisecond     // actual streaming generation duration
	m.turnStartTokensOut = 100
	m.tokensOut = 200 // +100 tokens in 0.5s => ~200.0 tok/s

	m.handleBusEvent(busEv(events.AgentTurnEnd, map[string]any{}).ev)

	if m.lastTurnTPS < 150 || m.lastTurnTPS > 250 {
		t.Fatalf("expected TPS based on generation time (~200 tok/s), got %v", m.lastTurnTPS)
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
