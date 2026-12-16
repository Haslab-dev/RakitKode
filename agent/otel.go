package agent

import (
	"encoding/json"
	"os"
	"sync"
	"time"
)

// OTelSpan is a lightweight, zero-dependency OpenTelemetry-compatible span
// emitted as JSONL when RAKIT_OTEL_FILE is set.
type OTelSpan struct {
	SessionID  string            `json:"session_id"`
	Name       string            `json:"name"`
	StartTime  time.Time         `json:"start_time"`
	DurationMs int64             `json:"duration_ms"`
	Status     string            `json:"status"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

var otelMu sync.Mutex

// EmitOTelSpan appends a span JSON line to RAKIT_OTEL_FILE if configured.
func EmitOTelSpan(span OTelSpan) {
	path := os.Getenv("RAKIT_OTEL_FILE")
	if path == "" {
		return
	}
	if span.Status == "" {
		span.Status = "ok"
	}
	line, err := json.Marshal(span)
	if err != nil {
		return
	}
	otelMu.Lock()
	defer otelMu.Unlock()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
}
