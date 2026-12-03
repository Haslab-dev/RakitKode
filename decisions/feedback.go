package decisions

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Haslab-dev/RakitKode/llm"
)

// FeedbackEvent is one routing observation captured at Route() time and
// enriched with the turn outcome afterwards. Events are appended as JSONL
// lines to <dataDir>/routing_feedback.jsonl and later mined by the trainer
// (scripts/train_small_model.py --feedback) as reinforcement examples.
type FeedbackEvent struct {
	// Set at routing time.
	TS         string   `json:"ts"`         // RFC3339
	Prompt     string   `json:"prompt"`     // raw user goal
	Category   string   `json:"category"`   // predicted category
	Source     string   `json:"source"`     // "local" | "jev" | "fallback"
	Confidence float64  `json:"confidence"` // model confidence
	Routed     []string `json:"routed"`     // tool names in the routed set

	// Set at outcome time (RecordOutcome).
	Used     []string `json:"used,omitempty"`      // tool names actually executed
	Outcome  string   `json:"outcome,omitempty"`   // success | error | user_stop
	ErrorMsg string   `json:"error_msg,omitempty"` // finishTurn errMsg, if any
	Reward   float64  `json:"reward,omitempty"`    // computed by ScoreEvent

	// Trainer hints (export time).
	SuggestedCategory string  `json:"suggested_category,omitempty"`
	Weight            float64 `json:"weight,omitempty"`
}

// FeedbackLogger appends routing feedback events to a JSONL file. Safe for
// concurrent use. A nil *FeedbackLogger is a no-op (fail-open).
type FeedbackLogger struct {
	mu   sync.Mutex
	path string
	f    *os.File
	w    *bufio.Writer
}

// NewFeedbackLogger opens (creating if needed) <dataDir>/routing_feedback.jsonl.
func NewFeedbackLogger(dataDir string) *FeedbackLogger {
	if dataDir == "" {
		return nil
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil
	}
	path := filepath.Join(dataDir, "routing_feedback.jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil
	}
	return &FeedbackLogger{path: path, f: f, w: bufio.NewWriter(f)}
}

// Record appends one routing event (call right after Route()).
func (fl *FeedbackLogger) Record(ev *FeedbackEvent) {
	if fl == nil || ev == nil {
		return
	}
	if ev.TS == "" {
		ev.TS = time.Now().UTC().Format(time.RFC3339)
	}
	fl.mu.Lock()
	defer fl.mu.Unlock()
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	_, _ = fl.w.Write(b)
	_, _ = fl.w.WriteString("\n")
	_ = fl.w.Flush()
}

// RecordOutcome finds the newest unresolved event matching the prompt and
// fills in the turn result, then rewrites that line in place. Matching is by
// prompt text + missing outcome, which is sufficient because one turn routes
// one goal.
func (fl *FeedbackLogger) RecordOutcome(prompt, outcome, errMsg string, used []string) {
	if fl == nil {
		return
	}
	fl.mu.Lock()
	defer fl.mu.Unlock()

	lines, err := readAllLines(fl.path)
	if err != nil || len(lines) == 0 {
		return
	}
	// Walk backwards: newest first.
	idx := -1
	for i := len(lines) - 1; i >= 0; i-- {
		var ev FeedbackEvent
		if json.Unmarshal([]byte(lines[i]), &ev) != nil {
			continue
		}
		if ev.Prompt == prompt && ev.Outcome == "" {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	var ev FeedbackEvent
	if json.Unmarshal([]byte(lines[idx]), &ev) != nil {
		return
	}
	ev.Used = used
	ev.Outcome = outcome
	ev.ErrorMsg = errMsg
	ev.Reward = ScoreEvent(&ev)
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	lines[idx] = string(b)
	rewriteFile(fl.path, lines)
}

// Close flushes and closes the underlying file.
func (fl *FeedbackLogger) Close() {
	if fl == nil {
		return
	}
	fl.mu.Lock()
	defer fl.mu.Unlock()
	_ = fl.w.Flush()
	_ = fl.f.Close()
}

// --- reward scoring -------------------------------------------------------

// ScoreEvent computes the reinforcement reward for one completed routing
// event. Higher is better. The scale:
//
//	+1.0  correct category (every executed tool was in the routed set)
//	+0.6  partial hit (some executed tools were routed)
//	-0.4  escalated to Jev on a low-confidence local prediction that a
//	      tool-run proved locally solvable (used tools were all routed ones)
//	-0.8  misroute (executed tool was outside the routed set entirely)
//	-1.5  user stopped the turn mid-execution (strong negative signal)
//
// Outcome "error" alone is neutral (provider failures are not routing's
// fault); the tool-set evidence dominates.
func ScoreEvent(ev *FeedbackEvent) float64 {
	if ev == nil || ev.Outcome == "" {
		return 0
	}
	switch ev.Outcome {
	case "user_stop":
		return -1.5
	case "error":
		// Provider/tool errors are not attributed to routing, but a stop
		// disguised as an error still counts.
		if strings.Contains(ev.ErrorMsg, "stopped by user") ||
			strings.Contains(ev.ErrorMsg, "context canceled") {
			return -1.5
		}
	}

	routedSet := make(map[string]bool, len(ev.Routed))
	for _, t := range ev.Routed {
		routedSet[t] = true
	}
	if len(ev.Used) == 0 {
		// No tools ran (pure conversation). Correct routing is invisible;
		// only penalize confident escalation-free nothing.
		return 0
	}
	inside, outside := 0, 0
	var outsideTools []string
	for _, u := range ev.Used {
		if routedSet[u] {
			inside++
		} else {
			outside++
			outsideTools = append(outsideTools, u)
		}
	}
	switch {
	case outside == 0 && inside > 0:
		return 1.0
	case inside > 0:
		return 0.6
	default:
		// Every executed tool was outside the routed set — a true misroute.
		ev.SuggestedCategory = SuggestCategoryFromTools(outsideTools)
		return -0.8
	}
}

// CategoryForTool maps a tool name to the routing category that should have
// included it. Mirrors filterToolsByCategory / isMCPToolName in jev.go.
func CategoryForTool(name string) string {
	lower := strings.ToLower(name)
	switch {
	case isMCPToolName(lower):
		return "mcp"
	}
	switch {
	case strings.HasPrefix(lower, "board"):
		return "board"
	case strings.HasPrefix(lower, "git"):
		return "git"
	}
	web := map[string]bool{"web_fetch": true, "web_search": true, "browser_navigate": true, "browser_click": true, "browser_snapshot": true}
	if web[lower] {
		return "web"
	}
	skills := map[string]bool{"create_skill": true, "load_skill": true, "skill": true, "call_skill": true, "run_skill": true, "invoke_skill": true, "list_skills": true}
	if skills[lower] {
		return "skills"
	}
	read := map[string]bool{"read": true, "index": true}
	if read[lower] {
		return "read"
	}
	modify := map[string]bool{"write": true, "edit": true, "multiedit": true, "apply_patch": true}
	if modify[lower] {
		return "modify"
	}
	exec := map[string]bool{"bash": true, "task_output": true, "task_stop": true, "task_list": true, "background_shell": true, "eval": true, "run_code": true, "python_eval": true}
	if exec[lower] {
		return "execute"
	}
	explore := map[string]bool{"find": true, "glob": true, "search": true, "grep": true, "list_dir": true, "ls": true}
	if explore[lower] {
		return "explore"
	}
	return "" // universal / unknown — no routing signal
}

// SuggestCategoryFromTools derives the category that should have been routed
// given the tools that were actually executed. Majority vote across tools.
func SuggestCategoryFromTools(tools []string) string {
	votes := make(map[string]int)
	for _, t := range tools {
		if c := CategoryForTool(t); c != "" {
			votes[c]++
		}
	}
	best, bestN := "", 0
	for c, n := range votes {
		if n > bestN {
			best, bestN = c, n
		}
	}
	return best
}

// --- JSONL helpers --------------------------------------------------------

func readAllLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines, sc.Err()
}

func rewriteFile(path string, lines []string) {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return
	}
	w := bufio.NewWriter(f)
	for _, l := range lines {
		_, _ = w.WriteString(l)
		_ = w.WriteByte('\n')
	}
	_ = w.Flush()
	_ = f.Close()
	_ = os.Rename(tmp, path)
}

// --- dynamic skills -------------------------------------------------------

// dynamicSkills holds the names of skills currently available to the agent,
// refreshed by the host each turn (ListSkills). Route() uses them to (a)
// force-allow skill tools when the prompt names an available skill and (b)
// bias the local category toward "skills" — no retraining needed for new
// skills.
type dynamicSkills struct {
	mu    sync.RWMutex
	names []string // lower-cased skill names
}

func (d *dynamicSkills) set(names []string) {
	if d == nil {
		return
	}
	lower := make([]string, 0, len(names))
	for _, n := range names {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" {
			lower = append(lower, n)
		}
	}
	d.mu.Lock()
	d.names = lower
	d.mu.Unlock()
}

// match returns the skill names (original casing not preserved) that appear
// in the prompt as word-boundary matches.
func (d *dynamicSkills) match(promptLower string) []string {
	if d == nil {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	var hits []string
	for _, n := range d.names {
		if matchWordBoundary(promptLower, n) {
			hits = append(hits, n)
		}
	}
	return hits
}

// matchWordBoundary reports whether name occurs in text delimited by
// non-alphanumeric characters on both sides.
func matchWordBoundary(text, name string) bool {
	if name == "" {
		return false
	}
	searchFrom := 0
	for {
		i := strings.Index(text[searchFrom:], name)
		if i < 0 {
			return false
		}
		i += searchFrom
		end := i + len(name)
		if (i == 0 || !isAlnumByte(text[i-1])) &&
			(end == len(text) || !isAlnumByte(text[end])) {
			return true
		}
		searchFrom = i + 1
		if searchFrom >= len(text) {
			return false
		}
	}
}

func isAlnumByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') || b == '_'
}

// DynamicSkillTools returns the skill-management tool definitions to force
// into the routed set when the prompt names an available skill.
func dynamicSkillToolDefs(all []llm.ToolDefinition) []llm.ToolDefinition {
	want := map[string]bool{
		"list_skills": true, "load_skill": true, "skill": true,
		"call_skill": true, "invoke_skill": true, "run_skill": true,
	}
	var out []llm.ToolDefinition
	for _, td := range all {
		if want[strings.ToLower(td.Function.Name)] {
			out = append(out, td)
		}
	}
	return out
}

// ExportFeedbackCorpus reads the feedback JSONL and returns scored events
// suitable as reinforcement training rows: misroutes (negative reward with a
// suggested category) and high-confidence local wins (positive reinforcement
// that pins correct behavior). Copy is returned for safety.
func ExportFeedbackCorpus(path string, minWeight float64) ([]FeedbackEvent, error) {
	lines, err := readAllLines(path)
	if err != nil {
		return nil, fmt.Errorf("read feedback log: %w", err)
	}
	var out []FeedbackEvent
	for _, l := range lines {
		var ev FeedbackEvent
		if json.Unmarshal([]byte(l), &ev) != nil {
			continue
		}
		if ev.Outcome == "" {
			continue
		}
		r := ev.Reward
		if ev.Reward == 0 {
			r = ScoreEvent(&ev)
		}
		weight := r
		if ev.SuggestedCategory == "" && weight >= 1.0 {
			weight = 0.5 // positive pins are useful but weaker than corrections
		}
		if abs64(weight) < minWeight {
			continue
		}
		ev.Weight = weight
		out = append(out, ev)
	}
	return out, nil
}

func abs64(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}
