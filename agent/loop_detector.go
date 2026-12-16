package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
)

const (
	DefaultLoopWindowSize         = 10
	DefaultLoopMaxRepeats         = 4
	DefaultDoomLoopBlockThreshold = 3
	DoomLoopMessage               = "Doom loop detected: the same tool was called repeatedly with identical arguments without making progress. Change your approach or arguments."
)

// ToolExecutionSignature represents an observed tool interaction (name, input, and result).
type ToolExecutionSignature struct {
	ToolName string
	Input    string
	Output   string
	Hash     string
}

// LoopDetector detects cyclic / spinning tool calls to prevent runaway agent loops
// and token exhaustion when the model gets stuck repeating failed operations.
type LoopDetector struct {
	mu                    sync.Mutex
	windowSize            int
	maxRepeats            int
	window                []ToolExecutionSignature
	hasLoop               bool
	loopTool              string
	loopCount             int
	consecutiveInputHash  string
	consecutiveInputCount int
	consecutiveInputTool  string
}

// NewLoopDetector initializes a LoopDetector with configurable sliding window and repeat threshold.
func NewLoopDetector(windowSize, maxRepeats int) *LoopDetector {
	if windowSize <= 0 {
		windowSize = DefaultLoopWindowSize
	}
	if maxRepeats <= 0 {
		maxRepeats = DefaultLoopMaxRepeats
	}
	return &LoopDetector{
		windowSize: windowSize,
		maxRepeats: maxRepeats,
		window:     make([]ToolExecutionSignature, 0, windowSize),
	}
}

// NormalizeJSONInput canonicalizes JSON tool arguments by sorting object keys
// and trimming string values so key reordering or outer whitespace does not
// bypass loop detection. Falls back to strings.TrimSpace for non-JSON inputs.
func NormalizeJSONInput(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err != nil {
		return trimmed
	}
	v = trimJSONStrings(v)
	b, err := json.Marshal(v)
	if err != nil {
		return trimmed
	}
	return string(b)
}

func trimJSONStrings(v any) any {
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case []any:
		for i, item := range val {
			val[i] = trimJSONStrings(item)
		}
		return val
	case map[string]any:
		for k, item := range val {
			val[k] = trimJSONStrings(item)
		}
		return val
	default:
		return v
	}
}

// ComputeSignature calculates a stable hex-encoded SHA-256 hash for a tool execution.
func ComputeSignature(toolName, input, output string) string {
	normInput := NormalizeJSONInput(input)
	h := sha256.New()
	io.WriteString(h, toolName)
	io.WriteString(h, "\x00")
	io.WriteString(h, normInput)
	io.WriteString(h, "\x00")
	io.WriteString(h, output)
	io.WriteString(h, "\x00")
	return hex.EncodeToString(h.Sum(nil))
}

// ComputeInputHash calculates a stable hex-encoded SHA-256 hash for a tool input.
func ComputeInputHash(toolName, input string) string {
	normInput := NormalizeJSONInput(input)
	h := sha256.New()
	io.WriteString(h, toolName)
	io.WriteString(h, "\x00")
	io.WriteString(h, normInput)
	return hex.EncodeToString(h.Sum(nil))
}

// Record adds a tool interaction to the sliding window and evaluates whether
// the agent has entered a repetitive loop.
// Returns (isLoop, repeatCount, offendingToolName).
func (d *LoopDetector) Record(toolName, input, output string) (bool, int, string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	hash := ComputeSignature(toolName, input, output)
	sig := ToolExecutionSignature{
		ToolName: toolName,
		Input:    input,
		Output:   output,
		Hash:     hash,
	}

	// 1. Consecutive identical input loop check
	inputHash := ComputeInputHash(toolName, input)
	if inputHash == d.consecutiveInputHash {
		d.consecutiveInputCount++
	} else {
		d.consecutiveInputHash = inputHash
		d.consecutiveInputCount = 1
		d.consecutiveInputTool = toolName
	}

	if d.consecutiveInputCount > d.maxRepeats {
		d.hasLoop = true
		d.loopTool = toolName
		d.loopCount = d.consecutiveInputCount
		return true, d.consecutiveInputCount, toolName
	}

	d.window = append(d.window, sig)
	if len(d.window) > d.windowSize {
		d.window = d.window[len(d.window)-d.windowSize:]
	}

	// Count occurrences of signatures within current sliding window
	counts := make(map[string]int)
	toolNames := make(map[string]string)
	for _, entry := range d.window {
		counts[entry.Hash]++
		toolNames[entry.Hash] = entry.ToolName
	}

	maxCount := 0
	loopTool := ""
	for h, count := range counts {
		if count > maxCount {
			maxCount = count
			loopTool = toolNames[h]
		}
	}

	if maxCount > d.maxRepeats {
		d.hasLoop = true
		d.loopTool = loopTool
		d.loopCount = maxCount
		return true, maxCount, loopTool
	}

	return false, maxCount, ""
}

// IsConsecutiveDoomLoop checks before tool execution whether the exact same
// (toolName, normalized input) has already run consecutively >= threshold-1 times.
func (d *LoopDetector) IsConsecutiveDoomLoop(toolName, input string, threshold int) bool {
	if threshold <= 1 {
		threshold = DefaultDoomLoopBlockThreshold
	}
	inputHash := ComputeInputHash(toolName, input)
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.consecutiveInputHash == inputHash && d.consecutiveInputCount >= threshold-1
}

// HasLoop checks if a loop has been flagged.
func (d *LoopDetector) HasLoop() (bool, string, int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.hasLoop, d.loopTool, d.loopCount
}

// Reset clears the sliding window history.
func (d *LoopDetector) Reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.window = d.window[:0]
	d.hasLoop = false
	d.loopTool = ""
	d.loopCount = 0
	d.consecutiveInputHash = ""
	d.consecutiveInputCount = 0
	d.consecutiveInputTool = ""
}

// FormatLoopWarning creates a descriptive diagnostic message when a loop is detected.
func FormatLoopWarning(toolName string, repeatCount int) string {
	return fmt.Sprintf("Agent circuit breaker triggered: tool '%s' was invoked with identical input and output %d times within recent steps without progress. Halting turn to prevent runaway token spend.", toolName, repeatCount)
}
