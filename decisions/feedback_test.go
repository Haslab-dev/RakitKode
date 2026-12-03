package decisions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Haslab-dev/RakitKode/llm"
)

func TestScoreEventRewards(t *testing.T) {
	tests := []struct {
		name string
		ev   *FeedbackEvent
		want float64
	}{
		{
			name: "all used tools inside routed set",
			ev:   &FeedbackEvent{Outcome: "success", Routed: []string{"bash", "read"}, Used: []string{"bash"}},
			want: 1.0,
		},
		{
			name: "partial hit",
			ev:   &FeedbackEvent{Outcome: "success", Routed: []string{"bash"}, Used: []string{"bash", "board_create_task"}},
			want: 0.6,
		},
		{
			name: "pure misroute suggests category",
			ev:   &FeedbackEvent{Outcome: "success", Routed: []string{"read"}, Used: []string{"board_create_task"}},
			want: -0.8,
		},
		{
			name: "user stop",
			ev:   &FeedbackEvent{Outcome: "user_stop"},
			want: -1.5,
		},
		{
			name: "provider error is neutral",
			ev:   &FeedbackEvent{Outcome: "error", ErrorMsg: "502 bad gateway", Routed: []string{"bash"}, Used: []string{"bash"}},
			want: 1.0,
		},
		{
			name: "cancel-disguised error counts as stop",
			ev:   &FeedbackEvent{Outcome: "error", ErrorMsg: "context canceled"},
			want: -1.5,
		},
		{
			name: "no tools used is neutral",
			ev:   &FeedbackEvent{Outcome: "success", Routed: []string{"read"}},
			want: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ScoreEvent(tc.ev)
			if got != tc.want {
				t.Fatalf("ScoreEvent = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestScoreEventMisrouteSuggestsCategory(t *testing.T) {
	ev := &FeedbackEvent{Outcome: "success", Routed: []string{"read", "index"}, Used: []string{"board_create_task", "board_update_task"}}
	if got := ScoreEvent(ev); got != -0.8 {
		t.Fatalf("reward = %v, want -0.8", got)
	}
	if ev.SuggestedCategory != "board" {
		t.Fatalf("suggested = %q, want board", ev.SuggestedCategory)
	}
}

func TestCategoryForTool(t *testing.T) {
	tests := map[string]string{
		"board_create_task":   "board",
		"git_status":          "git",
		"web_fetch":           "web",
		"browser_navigate":    "web",
		"load_skill":          "skills",
		"read":                "read",
		"edit":                "modify",
		"write":               "modify",
		"bash":                "execute",
		"background_shell":    "execute",
		"find":                "explore",
		"mcp_postgres__query": "mcp",
		"mcp__github":         "mcp",
	}
	for name, want := range tests {
		if got := CategoryForTool(name); got != want {
			t.Errorf("CategoryForTool(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestMatchWordBoundary(t *testing.T) {
	tests := []struct {
		text string
		name string
		want bool
	}{
		{"use the deploy-checklist skill", "deploy-checklist", true},
		{"pakai impeccable untuk review", "impeccable", true},
		{"undeploy-checklistx should not match", "deploy-checklist", false},
		{"my_skill2 is one identifier, no boundary", "skill2", false},
		{"", "x", false},
	}
	for _, tc := range tests {
		if got := matchWordBoundary(tc.text, tc.name); got != tc.want {
			t.Errorf("matchWordBoundary(%q, %q) = %v, want %v", tc.text, tc.name, got, tc.want)
		}
	}
}

func TestDynamicSkillsRouting(t *testing.T) {
	var ds dynamicSkills
	ds.set([]string{"Deploy-Checklist", "impeccable"})
	if hits := ds.match("use the deploy-checklist skill now"); len(hits) != 1 {
		t.Fatalf("hits = %v, want 1 match", hits)
	}

	all := []llm.ToolDefinition{
		{Function: llm.FunctionSpec{Name: "bash"}},
		{Function: llm.FunctionSpec{Name: "list_skills"}},
		{Function: llm.FunctionSpec{Name: "load_skill"}},
		{Function: llm.FunctionSpec{Name: "read"}},
	}

	r := &Router{}
	r.skills.set([]string{"deploy-checklist"})
	routed, cat := r.augmentWithDynamicSkills("run deploy-checklist please", all[:1], all)
	if cat != "skills" {
		t.Fatalf("cat = %q, want skills", cat)
	}
	names := map[string]bool{}
	for _, td := range routed {
		names[td.Function.Name] = true
	}
	if !names["list_skills"] || !names["load_skill"] || !names["bash"] {
		t.Fatalf("routed set missing skill tools: %v", names)
	}

	// No match: unchanged, no category override.
	routed2, cat2 := r.augmentWithDynamicSkills("just run the tests", all[:1], all)
	if cat2 != "" || len(routed2) != 1 {
		t.Fatalf("no-match path altered routing: cat=%q len=%d", cat2, len(routed2))
	}
}

func TestFeedbackLoggerRoundTrip(t *testing.T) {
	dir := t.TempDir()
	fl := NewFeedbackLogger(dir)
	if fl == nil {
		t.Fatal("logger nil")
	}
	ev := &FeedbackEvent{
		Prompt: "bikin task board baru", Category: "modify", Source: "local",
		Confidence: 0.4, Routed: []string{"write", "edit"},
	}
	fl.Record(ev)
	fl.RecordOutcome("bikin task board baru", "success", "", []string{"board_create_task"})
	fl.Close()

	var fl2 *FeedbackLogger // read file directly
	b, err := os.ReadFile(filepath.Join(dir, "routing_feedback.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var got FeedbackEvent
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("two lines? want one merged event: %v", err)
	}
	_ = fl2
	if got.Outcome != "success" || len(got.Used) != 1 || got.Used[0] != "board_create_task" {
		t.Fatalf("outcome not merged: %+v", got)
	}
	if got.Reward != -0.8 {
		t.Fatalf("reward = %v, want -0.8", got.Reward)
	}
	if got.SuggestedCategory != "board" {
		t.Fatalf("suggested = %q, want board", got.SuggestedCategory)
	}

	// Export: misroute passes the minWeight gate.
	events, err := ExportFeedbackCorpus(filepath.Join(dir, "routing_feedback.jsonl"), 0.5)
	if err != nil || len(events) != 1 {
		t.Fatalf("export = %v events, err %v", len(events), err)
	}
	if events[0].Weight != -0.8 {
		t.Fatalf("weight = %v, want -0.8", events[0].Weight)
	}
}

func TestNilFeedbackLoggerNoop(t *testing.T) {
	var fl *FeedbackLogger
	fl.Record(&FeedbackEvent{Prompt: "x"})    // must not panic
	fl.RecordOutcome("x", "success", "", nil) // must not panic
	fl.Close()                                // must not panic
}
