package agent

import "sync"

// schedToolMetadata describes concurrency and side-effect properties for a tool call.
type schedToolMetadata struct {
	Name            string
	ReadOnly        bool
	Destructive     bool
	ConcurrentSafe  *bool
	NeedsApproval   bool
	SideEffectScope string // none|session|workspace
	TimeoutMs       int
	MaxOutputBytes  int
}

var schedReadOnlySet = map[string]bool{
	"Read": true, "Glob": true, "Grep": true, "WebSearch": true, "WebFetch": true,
	"TodoRead": true, "TodoWrite": true, "AskUserQuestion": true, "Skill": true,
}

type schedToolEntry struct {
	Metadata schedToolMetadata
}

func (e *schedToolEntry) canRunInParallel() bool {
	m := &e.Metadata
	if m.Destructive {
		return false
	}
	if m.ConcurrentSafe != nil {
		return *m.ConcurrentSafe
	}
	if schedReadOnlySet[m.Name] || m.ReadOnly {
		return true
	}
	return m.SideEffectScope == "none" || m.SideEffectScope == ""
}

type schedToolRegistry struct {
	mu    sync.RWMutex
	tools map[string]*schedToolEntry
}

func newSchedToolRegistry() *schedToolRegistry {
	return &schedToolRegistry{tools: make(map[string]*schedToolEntry)}
}

func (r *schedToolRegistry) Register(e *schedToolEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools[e.Metadata.Name] = e
}

func (r *schedToolRegistry) Lookup(name string) (*schedToolEntry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.tools[name]
	return e, ok
}

type schedToolCall struct {
	ID    string
	Name  string
	Input map[string]any
}

type toolSchedule struct {
	ParallelGroups [][]int
}

// scheduleTools groups tool calls by topological dependency level, batching
// concurrent-safe calls up to maxConcurrency and isolating mutating calls.
func scheduleTools(reg *schedToolRegistry, calls []schedToolCall, maxConcurrency int) *toolSchedule {
	if maxConcurrency <= 0 {
		maxConcurrency = 10
	}
	levels := make([]int, len(calls))
	byID := make(map[string]int, len(calls))
	for i, c := range calls {
		byID[c.ID] = i
	}
	for i := range calls {
		lvl := 0
		for _, dep := range schedDepIDs(calls[i].Input) {
			if j, ok := byID[dep]; ok && j != i {
				if levels[j]+1 > lvl {
					lvl = levels[j] + 1
				}
			}
		}
		levels[i] = lvl
	}

	sched := &toolSchedule{}
	maxLevel := 0
	for _, l := range levels {
		if l > maxLevel {
			maxLevel = l
		}
	}
	for lvl := 0; lvl <= maxLevel; lvl++ {
		var parallelIdx []int
		for i := range calls {
			if levels[i] != lvl {
				continue
			}
			e, _ := reg.Lookup(calls[i].Name)
			if e != nil && e.canRunInParallel() {
				parallelIdx = append(parallelIdx, i)
				continue
			}
			sched.ParallelGroups = append(sched.ParallelGroups, []int{i})
		}
		for start := 0; start < len(parallelIdx); start += maxConcurrency {
			end := start + maxConcurrency
			if end > len(parallelIdx) {
				end = len(parallelIdx)
			}
			sched.ParallelGroups = append(sched.ParallelGroups, parallelIdx[start:end])
		}
	}
	return sched
}

func schedDepIDs(input map[string]any) []string {
	v, ok := input["dependsOn"]
	if !ok {
		return nil
	}
	switch t := v.(type) {
	case string:
		return []string{t}
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}
