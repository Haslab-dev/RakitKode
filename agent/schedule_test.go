package agent

import (
	"testing"
	"time"

	"github.com/Haslab-dev/RakitKode/events"
	"github.com/Haslab-dev/RakitKode/llm"
	"github.com/Haslab-dev/RakitKode/search"
	"github.com/Haslab-dev/RakitKode/tools"
)

func TestNextCronTime(t *testing.T) {
	// 2026-01-01 is a Thursday.
	base := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		expr string
		want time.Time
	}{
		{"*/5 * * * *", time.Date(2026, 1, 1, 10, 5, 0, 0, time.UTC)},
		{"0 9 * * *", time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)},
		{"30 14 * * 1", time.Date(2026, 1, 5, 14, 30, 0, 0, time.UTC)},
		{"0 0 1 * *", time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)},
	}
	for _, tt := range tests {
		got, err := nextCronTime(tt.expr, base)
		if err != nil {
			t.Fatalf("%s: %v", tt.expr, err)
		}
		if !got.Equal(tt.want) {
			t.Fatalf("%s: got %s, want %s", tt.expr, got, tt.want)
		}
	}
}

func TestNextCronTimeInvalid(t *testing.T) {
	if _, err := nextCronTime("bad", time.Now()); err == nil {
		t.Fatal("expected error for invalid cron")
	}
	if _, err := nextCronTime("* * *", time.Now()); err == nil {
		t.Fatal("expected error for wrong field count")
	}
}

func TestScheduleEarlyWakeOnTaskCompletion(t *testing.T) {
	tempDir := t.TempDir()
	bus := events.NewBus()
	llmClient := llm.NewLLMClient(tempDir)
	toolReg := tools.NewRegistry(search.NewSearchManager())
	m := NewManager(llmClient, toolReg, nil, nil, nil, nil, bus, tempDir)
	sess, err := m.CreateSession("test-early-wake", RoleCoding, tempDir)
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}

	task, err := toolReg.StartBackgroundCommand(sess.ID, "sleep 0.15 && printf done", tempDir)
	if err != nil {
		t.Fatalf("StartBackgroundCommand failed: %v", err)
	}

	schedUpdateCh := make(chan events.Event, 8)
	unsub := bus.Subscribe(events.AgentScheduleUpdate, func(ev events.Event) {
		if ev.Data["session_id"] == sess.ID {
			select {
			case schedUpdateCh <- ev:
			default:
			}
		}
	})
	defer unsub()

	schedID, err := (&sessionBridge{m: m, sessionID: sess.ID}).ScheduleTimer(60*time.Second, "", "check build", task.ID)
	if err != nil {
		t.Fatalf("ScheduleTimer failed: %v", err)
	}

	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-schedUpdateCh:
			if ev.Data["id"] == schedID && ev.Data["status"] == "fired" {
				if early, _ := ev.Data["early"].(bool); !early {
					t.Fatalf("expected early=true on schedule fired event, got %v", ev.Data)
				}
				return
			}
		case <-deadline:
			t.Fatalf("expected 60s schedule %s to wake early when task %s completed", schedID, task.ID)
		}
	}
}
