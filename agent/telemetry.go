package agent

import (
	"sync"
	"time"
)

// TurnTelemetry is one completed turn's observability sample. It captures the
// effective routing tier, the reasoning effort actually sent on the wire, how
// many times the KV-cache prefix was busted, whether the turn escalated from
// the fast tier to the reasoning tier (Long Horizon), and the TTFT vs total
// latency split.
type TurnTelemetry struct {
	// SessionID is the owning session.
	SessionID string `json:"session_id"`
	// Turn is the 1-based turn counter within the session.
	Turn int `json:"turn"`
	// Tier is the effective tier used for this turn: "fast" or "reasoning".
	Tier string `json:"tier"`
	// Model is the model the turn was dispatched against.
	Model string `json:"model"`
	// Effort is the effective reasoning effort that reached the wire.
	// Empty means "provider default" (nothing was sent).
	Effort string `json:"effort"`
	// CacheBusts counts prefix-fingerprint changes observed during the turn.
	CacheBusts int `json:"cache_busts"`
	// Escalated is true when a fast-pinned session escalated to reasoning
	// because it entered Long Horizon (an active goal) or plan mode.
	Escalated bool `json:"escalated"`
	// Steps is the number of LLM calls made in this turn.
	Steps int `json:"steps"`
	// TTFT is the time from request start to the first streamed token.
	// Zero when the provider never emitted a first delta.
	TTFT time.Duration `json:"ttft_ns"`
	// Total is the wall-clock duration of the whole turn.
	Total time.Duration `json:"total_ns"`
	// PromptTokens/CompletionTokens/CachedTokens are the turn's token deltas.
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	CachedTokens     int `json:"cached_tokens"`
	// HTTP400 is true when the turn failed with an HTTP 400 from the provider.
	HTTP400 bool `json:"http_400"`
	// Errored is true when the turn ended with a provider error.
	Errored bool `json:"errored"`
	// EndReason is a short label describing how the turn terminated.
	EndReason string `json:"end_reason,omitempty"`
	// StartedAt is when the turn began.
	StartedAt time.Time `json:"started_at"`
}

// TelemetrySummary aggregates per-turn telemetry for a single session. All
// methods are safe for concurrent use: the zero value is NOT ready, construct
// one with NewTelemetrySummary (or via a session, which creates it lazily).
//
// It is deliberately session-scoped so a session's metrics survive compaction
// and can be surfaced by the TUI without reaching into rolling counters.
type TelemetrySummary struct {
	mu sync.Mutex

	turns          int
	fastTurns      int
	reasoningTurns int
	escalations    int
	cacheBusts     int
	bustyTurns     int
	http400Count   int
	erroredTurns   int
	steps          int

	ttftTotal time.Duration
	ttftCount int
	ttftMax   time.Duration

	turnTotalSum time.Duration
	turnMax      time.Duration

	promptTokens     int
	completionTokens int
	cachedTokens     int

	effortCounts map[string]int
	tierCounts   map[string]int

	last    TurnTelemetry
	hasLast bool
}

// NewTelemetrySummary returns an empty, ready-to-use summary.
func NewTelemetrySummary() *TelemetrySummary {
	return &TelemetrySummary{
		effortCounts: make(map[string]int),
		tierCounts:   make(map[string]int),
	}
}

// ensureTelemetry lazily attaches a summary to a session. Callers must hold
// the manager write lock, and must never call it while holding the summary's
// own mutex (there is no such ordering here: the summary lock is always the
// innermost one).
func ensureTelemetry(sess *Session) *TelemetrySummary {
	if sess == nil {
		return nil
	}
	if sess.Telemetry == nil {
		sess.Telemetry = NewTelemetrySummary()
	}
	return sess.Telemetry
}

// TelemetrySnapshot is a lock-free copy of a session's aggregate metrics,
// safe to hand to the UI.
type TelemetrySnapshot struct {
	Turns          int            `json:"turns"`
	FastTurns      int            `json:"fast_turns"`
	ReasoningTurns int            `json:"reasoning_turns"`
	Escalations    int            `json:"escalations"`
	CacheBusts     int            `json:"cache_busts"`
	BustyTurns     int            `json:"busty_turns"`
	HTTP400Count   int            `json:"http_400_count"`
	ErroredTurns   int            `json:"errored_turns"`
	Steps          int            `json:"steps"`
	TTFTAvgMs      float64        `json:"ttft_avg_ms"`
	TTFTMaxMs      float64        `json:"ttft_max_ms"`
	TurnAvgMs      float64        `json:"turn_avg_ms"`
	TurnMaxMs      float64        `json:"turn_max_ms"`
	PromptTokens   int            `json:"prompt_tokens"`
	CompTokens     int            `json:"completion_tokens"`
	CachedTokens   int            `json:"cached_tokens"`
	EffortCounts   map[string]int `json:"effort_counts"`
	TierCounts     map[string]int `json:"tier_counts"`
	Last           TurnTelemetry  `json:"last"`
	HasLast        bool           `json:"has_last"`
}

// RecordTurn folds one completed turn into the summary.
func (t *TelemetrySummary) RecordTurn(rec TurnTelemetry) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	// Defensive lazy init: a zero-value TelemetrySummary (e.g. embedded in a
	// struct literal that skipped NewTelemetrySummary) must not panic on the
	// first recorded turn.
	if t.effortCounts == nil {
		t.effortCounts = make(map[string]int)
	}
	if t.tierCounts == nil {
		t.tierCounts = make(map[string]int)
	}

	if rec.Turn == 0 {
		rec.Turn = t.turns + 1
	}
	t.turns++
	t.steps += rec.Steps

	tier := rec.Tier
	if tier == "" {
		tier = "unknown"
	}
	t.tierCounts[tier]++
	switch tier {
	case "fast":
		t.fastTurns++
	case "reasoning":
		t.reasoningTurns++
	}

	if rec.Escalated {
		t.escalations++
	}
	if rec.CacheBusts > 0 {
		t.cacheBusts += rec.CacheBusts
		t.bustyTurns++
	}
	if rec.HTTP400 {
		t.http400Count++
	}
	if rec.Errored {
		t.erroredTurns++
	}

	if rec.TTFT > 0 {
		t.ttftTotal += rec.TTFT
		t.ttftCount++
		if rec.TTFT > t.ttftMax {
			t.ttftMax = rec.TTFT
		}
	}
	if rec.Total > 0 {
		t.turnTotalSum += rec.Total
		if rec.Total > t.turnMax {
			t.turnMax = rec.Total
		}
	}

	t.promptTokens += rec.PromptTokens
	t.completionTokens += rec.CompletionTokens
	t.cachedTokens += rec.CachedTokens

	if rec.Effort != "" {
		t.effortCounts[rec.Effort]++
	} else {
		t.effortCounts["default"]++
	}

	t.last = rec
	t.hasLast = true
}

// Snapshot returns a consistent copy of the current aggregates.
func (t *TelemetrySummary) Snapshot() TelemetrySnapshot {
	if t == nil {
		return TelemetrySnapshot{EffortCounts: map[string]int{}, TierCounts: map[string]int{}}
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	s := TelemetrySnapshot{
		Turns:          t.turns,
		FastTurns:      t.fastTurns,
		ReasoningTurns: t.reasoningTurns,
		Escalations:    t.escalations,
		CacheBusts:     t.cacheBusts,
		BustyTurns:     t.bustyTurns,
		HTTP400Count:   t.http400Count,
		ErroredTurns:   t.erroredTurns,
		Steps:          t.steps,
		PromptTokens:   t.promptTokens,
		CompTokens:     t.completionTokens,
		CachedTokens:   t.cachedTokens,
		EffortCounts:   make(map[string]int, len(t.effortCounts)),
		TierCounts:     make(map[string]int, len(t.tierCounts)),
		Last:           t.last,
		HasLast:        t.hasLast,
	}
	for k, v := range t.effortCounts {
		s.EffortCounts[k] = v
	}
	for k, v := range t.tierCounts {
		s.TierCounts[k] = v
	}
	if t.ttftCount > 0 {
		s.TTFTAvgMs = float64(t.ttftTotal) / float64(t.ttftCount) / float64(time.Millisecond)
	}
	if t.ttftMax > 0 {
		s.TTFTMaxMs = float64(t.ttftMax) / float64(time.Millisecond)
	}
	if t.turns > 0 {
		s.TurnAvgMs = float64(t.turnTotalSum) / float64(t.turns) / float64(time.Millisecond)
	}
	if t.turnMax > 0 {
		s.TurnMaxMs = float64(t.turnMax) / float64(time.Millisecond)
	}
	return s
}

// recordTurnTelemetry folds a finished turn into its session's summary. It is
// safe to call from a deferred statement on any return path: a nil accumulator,
// a vanished session, or an already-recorded turn is a no-op.
//
// Lock order is always manager lock first, then the summary's own lock, so this
// never deadlocks against RecordTurn/Snapshot callers.
func (m *Manager) recordTurnTelemetry(acc *turnTelemetryAccumulator) {
	if acc == nil {
		return
	}
	rec, ok := acc.finishOnce("")
	if !ok {
		return
	}
	m.mu.Lock()
	tel := ensureTelemetry(m.sessions[acc.sessionID])
	// Drop the in-flight registration so the map does not grow per turn.
	if m.turnTelemetry != nil && m.turnTelemetry[acc.sessionID] == acc {
		delete(m.turnTelemetry, acc.sessionID)
	}
	m.mu.Unlock()
	if tel == nil {
		return
	}
	tel.RecordTurn(rec)
}

// flushTurnTelemetry folds a still-registered in-flight accumulator into the
// session summary *before* the session is marked idle.
//
// This ordering matters: the TUI's /cost polls telemetry once the session reads
// idle, so recording after the state flip would let a reader observe a finished
// turn that has not been counted yet. The deferred recordTurnTelemetry call
// remains as a fallback for paths that never reach finishTurn; finishOnce keeps
// the two from double-counting. Callers must hold the manager lock.
func (m *Manager) flushTurnTelemetryLocked(sessionID string) {
	acc := m.turnTelemetry[sessionID]
	if acc == nil {
		return
	}
	delete(m.turnTelemetry, sessionID)
	rec, ok := acc.finishOnce("")
	if !ok {
		return
	}
	if tel := ensureTelemetry(m.sessions[sessionID]); tel != nil {
		tel.RecordTurn(rec)
	}
}

// SessionTelemetry returns a copy of a session's telemetry aggregates, or a
// zero snapshot when the session has not run a turn yet.
func (m *Manager) SessionTelemetry(sessionID string) TelemetrySnapshot {
	m.mu.RLock()
	sess := m.sessions[sessionID]
	m.mu.RUnlock()
	if sess == nil || sess.Telemetry == nil {
		return TelemetrySnapshot{EffortCounts: map[string]int{}, TierCounts: map[string]int{}}
	}
	return sess.Telemetry.Snapshot()
}

// turnTelemetryAccumulator collects metrics while a turn runs. It is confined
// to a single turn goroutine except for the TTFT stamp, which the streaming
// callbacks may set from the same goroutine, so a small mutex guards it.
type turnTelemetryAccumulator struct {
	sessionID string
	turn      int
	startedAt time.Time

	mu           sync.Mutex
	firstTokenAt time.Time
	recorded     bool
	steps        int
	cacheBusts   int
	tier         string
	model        string
	effort       string
	escalated    bool
	promptTokens int
	compTokens   int
	cachedTokens int
	http400      bool
	errored      bool
	endReason    string
}

func newTurnAccumulator(sessionID string, turn int) *turnTelemetryAccumulator {
	return &turnTelemetryAccumulator{sessionID: sessionID, turn: turn, startedAt: time.Now()}
}

// markFirstToken stamps TTFT once; later deltas are ignored.
func (a *turnTelemetryAccumulator) markFirstToken() {
	if a == nil {
		return
	}
	a.mu.Lock()
	if a.firstTokenAt.IsZero() {
		a.firstTokenAt = time.Now()
	}
	a.mu.Unlock()
}

// setRouting records the effective tier, model and effort for this turn.
func (a *turnTelemetryAccumulator) setRouting(tier, model, effort string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	if tier != "" {
		a.tier = tier
	}
	if model != "" {
		a.model = model
	}
	a.effort = effort
	a.mu.Unlock()
}

// addCacheBust increments the per-turn cache-bust counter.
func (a *turnTelemetryAccumulator) addCacheBust() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.cacheBusts++
	a.mu.Unlock()
}

// noteStep counts one LLM call.
func (a *turnTelemetryAccumulator) noteStep() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.steps++
	a.mu.Unlock()
}

// noteProviderError classifies a provider failure for the turn record.
func (a *turnTelemetryAccumulator) noteProviderError(is400 bool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.errored = true
	if is400 {
		a.http400 = true
	}
	a.mu.Unlock()
}

// addUsage folds one step's token usage into the turn.
func (a *turnTelemetryAccumulator) addUsage(prompt, comp, cached int) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.promptTokens += prompt
	a.compTokens += comp
	a.cachedTokens += cached
	a.mu.Unlock()
}

// partial snapshots the accumulator mid-turn, without ending it. The deferred
// recorder still produces the authoritative final record.
func (a *turnTelemetryAccumulator) partial() TurnTelemetry {
	if a == nil {
		return TurnTelemetry{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rec := TurnTelemetry{
		SessionID:        a.sessionID,
		Turn:             a.turn,
		Tier:             a.tier,
		Model:            a.model,
		Effort:           a.effort,
		CacheBusts:       a.cacheBusts,
		Escalated:        a.escalated,
		Steps:            a.steps,
		Total:            time.Since(a.startedAt),
		PromptTokens:     a.promptTokens,
		CompletionTokens: a.compTokens,
		CachedTokens:     a.cachedTokens,
		HTTP400:          a.http400,
		Errored:          a.errored,
		StartedAt:        a.startedAt,
	}
	if !a.firstTokenAt.IsZero() {
		rec.TTFT = a.firstTokenAt.Sub(a.startedAt)
	}
	return rec
}

// finishOnce snapshots the accumulator at most once. The second and later calls
// report ok=false, so a turn is folded into the session summary exactly once
// regardless of whether finishTurn or the deferred fallback gets there first.
func (a *turnTelemetryAccumulator) finishOnce(endReason string) (TurnTelemetry, bool) {
	if a == nil {
		return TurnTelemetry{}, false
	}
	a.mu.Lock()
	if a.recorded {
		a.mu.Unlock()
		return TurnTelemetry{}, false
	}
	a.recorded = true
	a.mu.Unlock()
	// finish takes the same mutex, so it must be called after the unlock above.
	return a.finish(endReason), true
}

// finish snapshots the accumulator into a TurnTelemetry record.
func (a *turnTelemetryAccumulator) finish(endReason string) TurnTelemetry {
	if a == nil {
		return TurnTelemetry{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	rec := TurnTelemetry{
		SessionID:        a.sessionID,
		Turn:             a.turn,
		Tier:             a.tier,
		Model:            a.model,
		Effort:           a.effort,
		CacheBusts:       a.cacheBusts,
		Escalated:        a.escalated,
		Steps:            a.steps,
		Total:            now.Sub(a.startedAt),
		PromptTokens:     a.promptTokens,
		CompletionTokens: a.compTokens,
		CachedTokens:     a.cachedTokens,
		HTTP400:          a.http400,
		Errored:          a.errored,
		EndReason:        endReason,
		StartedAt:        a.startedAt,
	}
	if !a.firstTokenAt.IsZero() {
		rec.TTFT = a.firstTokenAt.Sub(a.startedAt)
	}
	return rec
}
