package tui

import (
	"regexp"
	"strings"
	"testing"

	"github.com/Haslab-dev/RakitKode/agent"
)

// ansiEscape matches SGR/ANSI control sequences so tests can assert against
// the visible text rather than the styled output.
var ansiEscape = regexp.MustCompile("\x1b\\[[0-9;]*m")

func plainText(lines []string) string {
	return ansiEscape.ReplaceAllString(strings.Join(lines, "\n"), "")
}

// TestContextSlashCommandTelemetrySummary verifies that /context surfaces the
// session TelemetrySummary digest (fast vs reasoning tiers, cache busts, and
// the HTTP 400 count) once the session has accumulated turns.
func TestContextSlashCommandTelemetrySummary(t *testing.T) {
	m := resize(newTestModel(t), 100, 40)
	m.modelName = "claude-3-5-sonnet"
	m.contextTokens = 42_000
	m.telemetry = agent.TelemetrySnapshot{
		Turns:          9,
		FastTurns:      6,
		ReasoningTurns: 3,
		Escalations:    1,
		CacheBusts:     4,
		BustyTurns:     2,
		HTTP400Count:   2,
	}

	lines, _ := m.handleSlashInput("/context")
	text := plainText(lines)

	if !strings.Contains(text, "TELEMETRY SUMMARY") {
		t.Fatalf("missing telemetry summary section in /context: %s", text)
	}
	if !strings.Contains(text, "fast 6 vs reasoning 3") {
		t.Fatalf("missing fast vs reasoning tier mix in /context: %s", text)
	}
	if !strings.Contains(text, "Cache Busts") || !strings.Contains(text, "4 on 2 turn(s)") {
		t.Fatalf("missing cache bust metric in /context: %s", text)
	}
	if !strings.Contains(text, "HTTP 400") || !strings.Contains(text, "2 (tool-loop invariant violated)") {
		t.Fatalf("missing http 400 count in /context: %s", text)
	}
}

// TestContextSlashCommandTelemetryClean ensures the healthy state is still
// rendered explicitly rather than omitted, so operators can confirm a zero
// rather than guess at missing output.
func TestContextSlashCommandTelemetryClean(t *testing.T) {
	m := resize(newTestModel(t), 100, 40)
	m.telemetry = agent.TelemetrySnapshot{
		Turns:          2,
		FastTurns:      2,
		ReasoningTurns: 0,
		CacheBusts:     0,
		BustyTurns:     0,
		HTTP400Count:   0,
	}

	lines, _ := m.handleSlashInput("/context")
	text := plainText(lines)

	if !strings.Contains(text, "fast 2 vs reasoning 0") {
		t.Fatalf("missing tier mix for clean session: %s", text)
	}
	if !strings.Contains(text, "tool-loop invariant held") {
		t.Fatalf("missing clean http 400 indicator: %s", text)
	}
}

// TestContextSlashCommandNoTelemetryUntilTurns guards the early-session case:
// with zero recorded turns the digest stays hidden to keep /context focused.
func TestContextSlashCommandNoTelemetryUntilTurns(t *testing.T) {
	m := resize(newTestModel(t), 100, 40)
	m.telemetry = agent.TelemetrySnapshot{}

	lines, _ := m.handleSlashInput("/context")
	text := plainText(lines)

	if strings.Contains(text, "TELEMETRY SUMMARY") {
		t.Fatalf("telemetry summary should be hidden with zero turns: %s", text)
	}
}
