package tools

import (
	"context"
	"testing"
	"time"
)

func TestBackgroundTaskLifecycle(t *testing.T) {
	r := NewRegistry(nil)
	task, err := r.StartBackgroundCommand("", "echo hello-bg && sleep 0.2", t.TempDir())
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if task.Status != TaskRunning {
		t.Fatalf("expected running, got %s", task.Status)
	}

	final, ok := r.WaitTask(context.Background(), task.ID, 5*time.Second)
	if !ok || final.Status != TaskCompleted {
		t.Fatalf("expected completed, got %s (ok=%v)", final.Status, ok)
	}
	if want := "hello-bg"; !contains(final.OutputTail, want) {
		t.Fatalf("tail %q missing %q", final.OutputTail, want)
	}
	if final.ExitCode != 0 {
		t.Fatalf("exit code %d", final.ExitCode)
	}

	// Notification drains exactly once.
	if notes := r.DrainTaskNotifications(task.SessionID); len(notes) != 0 {
		t.Fatalf("notifications for other session leaked: %+v", notes)
	}
	// The task had no session; drain with empty session returns nothing and
	// per-session drain after lookup-by-list should still work.
	tasks := r.ListTasks("")
	if len(tasks) == 0 {
		t.Fatal("task not listed")
	}
}

func TestBackgroundTaskStop(t *testing.T) {
	r := NewRegistry(nil)
	task, err := r.StartBackgroundCommand("sess-1", "sleep 30", t.TempDir())
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if !r.StopTask(task.ID) {
		t.Fatal("stop returned false for running task")
	}
	final, _ := r.WaitTask(context.Background(), task.ID, 5*time.Second)
	if final.Status != TaskStopped {
		t.Fatalf("expected stopped, got %s", final.Status)
	}
	if notes := r.DrainTaskNotifications("sess-1"); len(notes) != 1 {
		t.Fatalf("expected 1 notification, got %d", len(notes))
	}
	if notes := r.DrainTaskNotifications("sess-1"); len(notes) != 0 {
		t.Fatalf("notification not consumed: %d", len(notes))
	}
}

func TestTaskOutputTool(t *testing.T) {
	r := NewRegistry(nil)

	r.Register(taskOutputTool(r))

	task, err := r.StartBackgroundCommand("s", "printf out-xyz", t.TempDir())
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	r.WaitTask(context.Background(), task.ID, 5*time.Second)

	res, err := r.Execute(context.Background(), "task_output", `{"task_id":"`+task.ID+`","block":true,"timeout":5}`)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	m := res.(map[string]any)
	if m["status"] != string(TaskCompleted) {
		t.Fatalf("status %v", m["status"])
	}
	if _, ok := m["output_tail"]; !ok {
		t.Fatalf("missing output tail in %v", m)
	}
}

func TestBashWaitMsAndNotificationTimeout(t *testing.T) {
	r := NewRegistry(nil)
	r.Register(bashTool(r))

	// Fast command finishes within wait_ms synchronously and suppresses duplicate notification.
	fastRes, err := r.Execute(context.Background(), "bash", `{"command":"printf fast-ok","wait_ms":2000}`)
	if err != nil {
		t.Fatalf("fast bash execute: %v", err)
	}
	fm := fastRes.(map[string]any)
	if fm["status"] != string(TaskCompleted) {
		t.Fatalf("expected completed status, got %v", fm["status"])
	}
	if !contains(fm["stdout"].(string), "fast-ok") {
		t.Fatalf("expected fast-ok in stdout, got %v", fm["stdout"])
	}
	if notes := r.DrainTaskNotifications(""); len(notes) != 0 {
		t.Fatalf("expected no duplicate notification for fast wait_ms completion, got %d", len(notes))
	}

	// Slow command exceeds wait_ms, detaches into background, and returns task_id + running status.
	slowRes, err := r.Execute(context.Background(), "bash", `{"command":"sleep 0.5 && printf slow-ok","wait_ms":50}`)
	if err != nil {
		t.Fatalf("slow bash execute: %v", err)
	}
	sm := slowRes.(map[string]any)
	if sm["status"] != string(TaskRunning) {
		t.Fatalf("expected running status after wait_ms, got %v", sm["status"])
	}
	tid, _ := sm["task_id"].(string)
	if tid == "" {
		t.Fatalf("expected task_id when detached, got %v", sm)
	}
	doneCh, ok := r.TaskDoneChannel(tid)
	if !ok || doneCh == nil {
		t.Fatalf("expected live TaskDoneChannel for %s", tid)
	}
	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timeout waiting for slow background task %s", tid)
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
