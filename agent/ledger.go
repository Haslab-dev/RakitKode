package agent

import "sync"

// RunLedger tracks cumulative token usage and USD cost across a parent run
// and all subagents it spawns, enforcing an optional MaxBudgetUSD cap.
type RunLedger struct {
	mu               sync.Mutex
	maxBudgetUSD     float64
	promptTokens     int
	completionTokens int
	cachedTokens     int
	totalCostUSD     float64
}

// LedgerTotals is an immutable snapshot of RunLedger counters.
type LedgerTotals struct {
	PromptTokens     int
	CompletionTokens int
	CachedTokens     int
	TotalCostUSD     float64
}

// NewRunLedger creates a RunLedger with an optional USD budget cap (<= 0 means unlimited).
func NewRunLedger(maxBudgetUSD float64) *RunLedger {
	return &RunLedger{maxBudgetUSD: maxBudgetUSD}
}

// Add records token usage and USD cost into the ledger.
func (l *RunLedger) Add(prompt, completion, cached int, costUSD float64) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.promptTokens += prompt
	l.completionTokens += completion
	l.cachedTokens += cached
	l.totalCostUSD += costUSD
	l.mu.Unlock()
}

// Totals returns a snapshot of the ledger's accumulated usage and cost.
func (l *RunLedger) Totals() LedgerTotals {
	if l == nil {
		return LedgerTotals{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return LedgerTotals{
		PromptTokens:     l.promptTokens,
		CompletionTokens: l.completionTokens,
		CachedTokens:     l.cachedTokens,
		TotalCostUSD:     l.totalCostUSD,
	}
}

// Exhausted reports whether a positive MaxBudgetUSD cap has been reached.
func (l *RunLedger) Exhausted() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.maxBudgetUSD > 0 && l.totalCostUSD >= l.maxBudgetUSD
}
