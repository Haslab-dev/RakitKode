package decisions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Haslab-dev/RakitKode/llm"
)

const (
	defaultEndpoint = "https://api.typesafe.ai/v1/systemone"
	defaultModel    = "jev-latest"
)

// RouteDecision captures Jev's classification and confidence metrics for an agent turn.
type RouteDecision struct {
	Category   string  `json:"category"`
	Confidence float64 `json:"confidence"`
	NeedsTools float64 `json:"needs_tools"`
	Model      string  `json:"model"`
}

// RoleDecision captures Jev's sub-agent role recommendation and rationale.
type RoleDecision struct {
	Role       string  `json:"role"`
	Reason     string  `json:"reason"`
	Confidence float64 `json:"confidence"`
	Source     string  `json:"source"`
}

// SubagentCandidate represents a sub-agent definition available for Jev delegation.
type SubagentCandidate struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Role        string `json:"role"`
	Description string `json:"description"`
}

// SubagentDecision captures Jev's sub-agent recommendation.
type SubagentDecision struct {
	SelectedID string  `json:"selected_id"`
	Name       string  `json:"name"`
	Role       string  `json:"role"`
	Reason     string  `json:"reason"`
	Confidence float64 `json:"confidence"`
	Source     string  `json:"source"`
}

// RouterStats tracks cumulative usage metrics for Jev routing decisions.
type RouterStats struct {
	TotalRequests    int            `json:"total_requests"`
	TotalRoutes      int            `json:"total_routes"`
	CategoryCounts   map[string]int `json:"category_counts"`
	RoleCounts       map[string]int `json:"role_counts,omitempty"`
	PromptTokens     int64          `json:"prompt_tokens"`
	CompletionTokens int64          `json:"completion_tokens"`
	TotalTokens      int64          `json:"total_tokens"`
	TokensSaved      int64          `json:"tokens_saved"`
	TotalLatencyMs   int64          `json:"total_latency_ms"`
}

// Router uses TypeSafe AI's Jev model as a high-speed System One classifier
// to select the exact tools an LLM needs for a task, preventing token bloat,
// tool hallucinations, and inappropriate script execution.
type Router struct {
	mu            sync.RWMutex
	enabled       bool
	apiKey        string
	endpoint      string
	storePath     string
	client        *http.Client
	stats         RouterStats
	disabledUntil time.Time
	localEngine   *LocalDecisionEngine
	skills        dynamicSkills   // runtime skill names for dynamic routing
	feedback      *FeedbackLogger // optional routing feedback JSONL recorder
}

// JevRouter is an alias for Router.
type JevRouter = Router

// NewJevRouter creates a new TypeSafe AI Jev tool router.
func NewJevRouter(apiKey string, dataDir ...string) *JevRouter {
	return NewRouter(apiKey, dataDir...)
}

// NewRouter creates a new Jev tool router.
// If apiKey is empty, it attempts to load from environment or .env files.
// Optional dataDir specifies where to persist jev_stats.json.
func NewRouter(apiKey string, dataDir ...string) *Router {
	if apiKey == "" {
		apiKey = resolveAPIKey()
	}
	var storePath string
	if len(dataDir) > 0 && dataDir[0] != "" {
		storePath = filepath.Join(dataDir[0], "jev_stats.json")
	}
	enabled := false
	if apiKey != "" {
		enabled = true
	} else if env := strings.ToLower(strings.TrimSpace(os.Getenv("JEV_ENABLED"))); env == "true" || env == "1" {
		enabled = true
	} else if env := strings.ToLower(strings.TrimSpace(os.Getenv("RAKIT_ENABLE_JEV"))); env == "true" || env == "1" {
		enabled = true
	}
	r := &Router{
		enabled:   enabled,
		apiKey:    apiKey,
		endpoint:  defaultEndpoint,
		storePath: storePath,
		client: &http.Client{
			// Classification must stay fast, but 1.2s failed every request
			// during transient service slowdowns; 3s still bounds the
			// pre-turn hop tightly while riding out slow responses.
			Timeout: 3 * time.Second,
		},
		stats: RouterStats{
			CategoryCounts: make(map[string]int),
			RoleCounts:     make(map[string]int),
		},
		localEngine: NewLocalDecisionEngine(),
	}
	r.loadStats()
	return r
}

func (r *Router) loadStats() {
	if r.storePath == "" {
		return
	}
	data, err := os.ReadFile(r.storePath)
	if err != nil {
		return
	}
	var s RouterStats
	if err := json.Unmarshal(data, &s); err == nil {
		if s.CategoryCounts == nil {
			s.CategoryCounts = make(map[string]int)
		}
		if s.RoleCounts == nil {
			s.RoleCounts = make(map[string]int)
		}
		r.stats = s
	}
}

// SetEnabled toggles whether Jev remote routing is active.
// When disabled, the router seamlessly routes through the local small neural model.
func (r *Router) SetEnabled(enabled bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabled = enabled
}

// GetEnabled returns whether Jev is toggled on.
func (r *Router) GetEnabled() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.enabled
}

// IsEnabled returns true if Jev is enabled, has a valid API key, and is not in cooldown.
func (r *Router) IsEnabled() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.enabled && r.apiKey != "" && time.Now().After(r.disabledUntil)
}

// SetAPIKey dynamically updates the router's API key.
func (r *Router) SetAPIKey(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.apiKey = strings.TrimSpace(key)
}

// SetEndpoint overrides the routing service URL (default
// https://api.typesafe.ai/v1/systemone) so hosts can point at a
// self-hosted or proxied classifier.
// SetSkillNames refreshes the dynamic skill name list used for routing.
// Call after ListSkills each turn; new skills become routable instantly
// without retraining.
func (r *Router) SetSkillNames(names []string) { r.skills.set(names) }

// EnableFeedback turns on routing feedback JSONL capture in dataDir.
func (r *Router) EnableFeedback(dataDir string) {
	if fl := NewFeedbackLogger(dataDir); fl != nil {
		r.mu.Lock()
		r.feedback = fl
		r.mu.Unlock()
	}
}

// RecordRoutingOutcome attributes a finished turn to the newest unmatched
// feedback event for this prompt (success | error | user_stop).
func (r *Router) RecordRoutingOutcome(prompt, outcome, errMsg string, usedTools []string) {
	r.feedback.RecordOutcome(prompt, outcome, errMsg, usedTools)
}

// augmentWithDynamicSkills force-includes skill tools when the prompt names
// an available skill (word-boundary match), returning the augmented routed
// set and "skills" when a dynamic match fired ("" otherwise).
func (r *Router) augmentWithDynamicSkills(prompt string, routed, all []llm.ToolDefinition) ([]llm.ToolDefinition, string) {
	hits := r.skills.match(strings.ToLower(prompt))
	if len(hits) == 0 {
		return routed, ""
	}
	existing := make(map[string]bool, len(routed))
	for _, td := range routed {
		existing[strings.ToLower(td.Function.Name)] = true
	}
	for _, td := range dynamicSkillToolDefs(all) {
		if !existing[strings.ToLower(td.Function.Name)] {
			routed = append(routed, td)
		}
	}
	return routed, "skills"
}

// recordFeedback appends one routing event to the feedback JSONL (no-op when
// capture is disabled).
func (r *Router) recordFeedback(prompt, category, source string, dec *RouteDecision, routed []llm.ToolDefinition) {
	if r.feedback == nil {
		return
	}
	names := make([]string, 0, len(routed))
	for _, td := range routed {
		names = append(names, td.Function.Name)
	}
	var conf float64
	if dec != nil {
		conf = dec.Confidence
	}
	r.feedback.Record(&FeedbackEvent{
		Prompt: prompt, Category: category, Source: source,
		Confidence: conf, Routed: names,
	})
}

func (r *Router) SetEndpoint(url string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	url = strings.TrimSpace(url)
	if url != "" {
		r.endpoint = url
	}
}

// GetAPIKey returns the currently configured API key (masked or plain).
func (r *Router) GetAPIKey() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.apiKey
}

// SetLocalModel configures an optional local small model inference endpoint for decisions.
func (r *Router) SetLocalModel(endpoint, model, apiKey string) {
	if r.localEngine != nil {
		r.localEngine.SetLocalModel(endpoint, model, apiKey)
	}
}

// LocalEngine returns the underlying LocalDecisionEngine.
func (r *Router) LocalEngine() *LocalDecisionEngine {
	return r.localEngine
}

// AssessToolSafety performs safety and risk assessment on a tool call.
func (r *Router) AssessToolSafety(toolName string, args map[string]any) SafetyAssessment {
	if r.localEngine != nil {
		return r.localEngine.AssessToolSafety(toolName, args)
	}
	return SafetyAssessment{
		ToolName:           toolName,
		Risk:               RiskMedium,
		AutoApproveAllowed: true,
	}
}

// SuggestReflection provides failure recovery advice for tool calls.
func (r *Router) SuggestReflection(toolName string, args map[string]any, output string) string {
	if r.localEngine != nil {
		return r.localEngine.SuggestReflection(toolName, args, output)
	}
	return ""
}

// GetStats returns usage and performance metrics for the Jev tool router.
func (r *Router) GetStats() map[string]interface{} {
	r.mu.RLock()
	defer r.mu.RUnlock()
	counts := make(map[string]int)
	for k, v := range r.stats.CategoryCounts {
		counts[k] = v
	}
	roles := make(map[string]int)
	for k, v := range r.stats.RoleCounts {
		roles[k] = v
	}
	avgLatency := 0.0
	if r.stats.TotalRoutes > 0 {
		avgLatency = float64(r.stats.TotalLatencyMs) / float64(r.stats.TotalRoutes)
	}
	res := map[string]interface{}{
		"enabled":           r.apiKey != "",
		"has_key":           r.apiKey != "",
		"endpoint":          r.endpoint,
		"model":             defaultModel,
		"total_requests":    r.stats.TotalRequests,
		"total_routes":      r.stats.TotalRoutes,
		"category_counts":   counts,
		"role_counts":       roles,
		"prompt_tokens":     r.stats.PromptTokens,
		"completion_tokens": r.stats.CompletionTokens,
		"total_tokens":      r.stats.TotalTokens,
		"tokens_saved":      r.stats.TokensSaved,
		"avg_latency_ms":    avgLatency,
	}
	if r.localEngine != nil {
		res["local_stats"] = r.localEngine.GetStats()
	}
	return res
}

func (r *Router) recordRoute(category string, totalTools, filteredTools int, promptLen int, dur time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stats.TotalRequests++
	r.stats.TotalRoutes++
	if category == "" {
		category = "general"
	}
	if r.stats.CategoryCounts == nil {
		r.stats.CategoryCounts = make(map[string]int)
	}
	r.stats.CategoryCounts[category]++
	if totalTools > filteredTools {
		// Pruned tool definitions save roughly ~80 tokens per schema
		r.stats.TokensSaved += int64(totalTools-filteredTools) * 80
	}
	pTok := int64(promptLen/4 + 180)
	cTok := int64(45)
	r.stats.PromptTokens += pTok
	r.stats.CompletionTokens += cTok
	r.stats.TotalTokens += pTok + cTok
	r.stats.TotalLatencyMs += dur.Milliseconds()

	if r.storePath != "" {
		if data, err := json.MarshalIndent(r.stats, "", "  "); err == nil {
			_ = os.WriteFile(r.storePath, data, 0644)
		}
	}
}

func (r *Router) recordRoleDecision(role string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stats.TotalRequests++
	if role == "" {
		role = "coding"
	}
	if r.stats.RoleCounts == nil {
		r.stats.RoleCounts = make(map[string]int)
	}
	r.stats.RoleCounts[role]++
	if r.storePath != "" {
		if data, err := json.MarshalIndent(r.stats, "", "  "); err == nil {
			_ = os.WriteFile(r.storePath, data, 0644)
		}
	}
}

// DecideAgentRole queries Jev to classify a task into the optimal sub-agent role
// ('research', 'planning', 'coding', or a custom role). If Jev is not configured,
// times out, or fails, it falls back to fast heuristic role decision.
func (r *Router) DecideAgentRole(ctx context.Context, task string, availableRoles []string) *RoleDecision {
	task = strings.TrimSpace(task)
	if task == "" {
		return &RoleDecision{
			Role:       "coding",
			Reason:     "Empty task provided; default coding agent assigned.",
			Confidence: 1.0,
			Source:     "default",
		}
	}

	fallbackRole := func() *RoleDecision {
		if r.localEngine != nil {
			return r.localEngine.DecideRole(ctx, task, availableRoles)
		}
		return HeuristicRoleDecision(task, availableRoles)
	}

	if !r.IsEnabled() {
		return fallbackRole()
	}

	r.mu.RLock()
	apiKey := r.apiKey
	endpoint := r.endpoint
	r.mu.RUnlock()

	reqBody := jevRequest{
		State: task,
		Model: defaultModel,
		Questions: map[string]jevQuestion{
			"role": {
				Type:         "choice",
				Instructions: "Which sub-agent role is best suited to execute this task?",
				Criteria: map[string]string{
					"research": "Deep codebase exploration, finding references, reading documentation, analyzing code structure or security audits without making file modifications",
					"planning": "High-level architecture planning, decomposing complex goals into structured roadmaps or execution steps",
					"coding":   "Writing or modifying code, refactoring, fixing bugs, creating files, running scripts, builds or test suites",
				},
			},
		},
	}

	jsonBytes, err := json.Marshal(reqBody)
	if err != nil {
		return fallbackRole()
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewBuffer(jsonBytes))
	if err != nil {
		return fallbackRole()
	}

	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := r.client.Do(httpReq)
	if err != nil {
		log.Printf("[jev-agent-router] request error (falling back to local smart decision): %v", err)
		return fallbackRole()
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		log.Printf("[jev-agent-router] API returned status %d (falling back to local smart decision)", resp.StatusCode)
		return fallbackRole()
	}

	var jevResp jevResponse
	if err := json.NewDecoder(resp.Body).Decode(&jevResp); err != nil {
		return fallbackRole()
	}

	roleAns, ok := jevResp.Answers["role"]
	if !ok || roleAns.Choice == "" {
		return fallbackRole()
	}

	chosenRole := strings.ToLower(strings.TrimSpace(roleAns.Choice))
	confidence := roleAns.Confidence
	if confidence == 0 {
		confidence = 0.95
	}

	reason := ""
	switch chosenRole {
	case "research":
		reason = "Jev classified this task as deep codebase exploration, symbol investigation, or audit without mutating files."
	case "planning":
		reason = "Jev classified this task as strategic architectural planning, goal decomposition, or roadmap synthesis."
	case "coding":
		reason = "Jev classified this task as active code implementation, editing, refactoring, or terminal verification."
	default:
		reason = fmt.Sprintf("Jev assigned role %q based on task requirements.", chosenRole)
	}

	r.recordRoleDecision(chosenRole)

	return &RoleDecision{
		Role:       chosenRole,
		Reason:     reason,
		Confidence: confidence,
		Source:     "jev",
	}
}

// HeuristicRoleDecision determines the optimal sub-agent role using fast keyword and intent heuristics.
func HeuristicRoleDecision(task string, availableRoles []string) *RoleDecision {
	lower := strings.ToLower(task)

	// Check if a specific custom role name from availableRoles is explicitly mentioned in the task
	for _, role := range availableRoles {
		normalized := strings.ToLower(strings.TrimSpace(role))
		if normalized != "" && normalized != "auto" && normalized != "coding" && normalized != "research" && normalized != "planning" {
			if strings.Contains(lower, normalized) {
				return &RoleDecision{
					Role:       normalized,
					Reason:     fmt.Sprintf("Task explicitly matches configured sub-agent role %q.", role),
					Confidence: 0.95,
					Source:     "heuristic",
				}
			}
		}
	}

	planningWords := []string{
		"plan", "roadmap", "architecture", "design", "spec", "specification",
		"break down", "breakdown", "decompose", "strategy", "phases", "milestone",
		"blueprint", "proposal", "step-by-step plan",
	}
	researchWords := []string{
		"research", "investigate", "find where", "where is", "trace", "explore",
		"audit", "analyze", "inspect", "read", "understand", "explain", "locate",
		"how does", "why does", "search for", "look into", "check how", "review codebase",
		"find symbol", "find usage", "list files", "overview",
	}
	codingWords := []string{
		"implement", "fix", "bug", "refactor", "code", "write", "edit",
		"update", "patch", "create", "add", "delete", "remove", "build",
		"test", "run", "install", "script", "benchmark", "optimize code",
		"format", "lint", "compile", "wire", "integrate",
	}

	planningScore := 0
	for _, w := range planningWords {
		if strings.Contains(lower, w) {
			planningScore += 2
		}
	}

	researchScore := 0
	for _, w := range researchWords {
		if strings.Contains(lower, w) {
			researchScore += 2
		}
	}

	codingScore := 0
	for _, w := range codingWords {
		if strings.Contains(lower, w) {
			codingScore += 2
		}
	}

	if planningScore > 0 && planningScore >= researchScore && planningScore >= codingScore {
		return &RoleDecision{
			Role:       "planning",
			Reason:     "Task involves high-level architectural planning, goal decomposition, or roadmap synthesis without file mutations.",
			Confidence: 0.90,
			Source:     "heuristic",
		}
	}

	if researchScore > 0 && researchScore >= codingScore {
		return &RoleDecision{
			Role:       "research",
			Reason:     "Task involves deep codebase exploration, symbol discovery, or literature audit without needing file mutations.",
			Confidence: 0.92,
			Source:     "heuristic",
		}
	}

	if codingScore > 0 {
		return &RoleDecision{
			Role:       "coding",
			Reason:     "Task requires hands-on implementation, bug fixing, file editing, or terminal verification.",
			Confidence: 0.95,
			Source:     "heuristic",
		}
	}

	return &RoleDecision{
		Role:       "coding",
		Reason:     "Default implementation role with full tool and terminal execution permissions.",
		Confidence: 0.80,
		Source:     "heuristic",
	}
}

// DecideSubagent selects the best-suited sub-agent candidate for a task to be delegated.
// It matches task semantics against candidates' names, roles, and descriptions.
func (r *Router) DecideSubagent(ctx context.Context, task string, candidates []SubagentCandidate) *SubagentDecision {
	task = strings.TrimSpace(task)
	if len(candidates) == 0 {
		return &SubagentDecision{
			SelectedID: "coding",
			Name:       "Coding Agent",
			Role:       "coding",
			Reason:     "No custom subagents configured; defaulting to coding agent.",
			Confidence: 0.8,
			Source:     "default",
		}
	}

	fallbackSubagent := func() *SubagentDecision {
		if r.localEngine != nil {
			return r.localEngine.DecideSubagent(ctx, task, candidates)
		}
		return HeuristicSubagentDecision(task, candidates)
	}

	if !r.IsEnabled() {
		return fallbackSubagent()
	}

	r.mu.RLock()
	apiKey := r.apiKey
	endpoint := r.endpoint
	r.mu.RUnlock()

	criteria := make(map[string]string)
	for _, c := range candidates {
		desc := c.Description
		if desc == "" {
			desc = fmt.Sprintf("%s agent with role %s", c.Name, c.Role)
		}
		criteria[c.ID] = fmt.Sprintf("%s: %s (role: %s)", c.Name, desc, c.Role)
	}

	reqBody := jevRequest{
		State: task,
		Model: defaultModel,
		Questions: map[string]jevQuestion{
			"selected_agent": {
				Type:         "choice",
				Instructions: "Which sub-agent is best suited to execute this delegated task?",
				Criteria:     criteria,
			},
		},
	}

	jsonBytes, err := json.Marshal(reqBody)
	if err != nil {
		return fallbackSubagent()
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewBuffer(jsonBytes))
	if err != nil {
		return fallbackSubagent()
	}

	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := r.client.Do(httpReq)
	if err != nil {
		log.Printf("[jev-subagent-router] request error (falling back to local smart decision): %v", err)
		return fallbackSubagent()
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		log.Printf("[jev-subagent-router] API returned status %d (falling back to local smart decision)", resp.StatusCode)
		return fallbackSubagent()
	}

	var jevResp jevResponse
	if err := json.NewDecoder(resp.Body).Decode(&jevResp); err != nil {
		return fallbackSubagent()
	}

	ans, ok := jevResp.Answers["selected_agent"]
	if !ok || ans.Choice == "" {
		return fallbackSubagent()
	}

	chosenID := strings.TrimSpace(ans.Choice)
	var matched *SubagentCandidate
	for _, c := range candidates {
		if strings.EqualFold(c.ID, chosenID) || strings.EqualFold(c.Name, chosenID) {
			matched = &c
			break
		}
	}

	if matched == nil {
		return fallbackSubagent()
	}

	confidence := ans.Confidence
	if confidence == 0 {
		confidence = 0.95
	}

	reason := fmt.Sprintf("Jev selected %q (%s) as the best match for the delegated task.", matched.Name, matched.Role)
	r.recordRoleDecision(matched.Role)

	return &SubagentDecision{
		SelectedID: matched.ID,
		Name:       matched.Name,
		Role:       matched.Role,
		Reason:     reason,
		Confidence: confidence,
		Source:     "jev",
	}
}

func tokenizeDecisionText(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' && r != '_'
	})
}

func matchesDecisionKeyword(lowerTask string, taskTokens []string, w string) bool {
	if len(w) <= 3 {
		return false
	}
	for _, tok := range taskTokens {
		if tok == w || tok == w+"s" || tok == w+"es" || tok == w+"er" || tok == w+"d" || tok == w+"ed" || tok == w+"ing" ||
			w == tok+"s" || w == tok+"es" || w == tok+"er" || w == tok+"r" || w == tok+"d" || w == tok+"ed" || w == tok+"ing" {
			return true
		}
		if len(w) > 4 && strings.HasSuffix(w, "y") && strings.HasPrefix(tok, w[:len(w)-1]) {
			return true
		}
		if len(tok) > 4 && strings.HasSuffix(tok, "y") && strings.HasPrefix(w, tok[:len(tok)-1]) {
			return true
		}
	}
	return len(w) >= 6 && strings.Contains(lowerTask, w)
}

// HeuristicSubagentDecision matches the task against candidate sub-agents using intent and keyword scoring.
func HeuristicSubagentDecision(task string, candidates []SubagentCandidate) *SubagentDecision {
	lowerTask := strings.ToLower(task)
	taskTokens := tokenizeDecisionText(task)

	// First, check for direct name or custom description matches
	bestScore := -1
	var bestCandidate *SubagentCandidate
	var matchReason string

	for i := range candidates {
		c := &candidates[i]
		if strings.EqualFold(c.ID, "orchestrator") || strings.EqualFold(c.Role, "orchestrator") {
			continue
		}
		score := 0
		lowerName := strings.ToLower(c.Name)
		lowerDesc := strings.ToLower(c.Description)

		// Name keyword match
		nameWords := tokenizeDecisionText(lowerName)
		for _, w := range nameWords {
			if matchesDecisionKeyword(lowerTask, taskTokens, w) {
				score += 5
			}
		}

		// Description keyword match
		descWords := tokenizeDecisionText(lowerDesc)
		for _, w := range descWords {
			if matchesDecisionKeyword(lowerTask, taskTokens, w) {
				score += 2
			}
		}

		if score > bestScore && score > 2 {
			bestScore = score
			bestCandidate = c
			matchReason = fmt.Sprintf("Task keywords matched the specialization of %q (%s).", c.Name, c.Description)
		}
	}

	if bestCandidate != nil {
		return &SubagentDecision{
			SelectedID: bestCandidate.ID,
			Name:       bestCandidate.Name,
			Role:       bestCandidate.Role,
			Reason:     matchReason,
			Confidence: 0.94,
			Source:     "heuristic",
		}
	}

	// Fallback to role-based heuristic
	roleDec := HeuristicRoleDecision(task, nil)
	// Find candidate matching this role
	for _, c := range candidates {
		if strings.EqualFold(c.Role, roleDec.Role) || strings.EqualFold(c.ID, roleDec.Role) {
			return &SubagentDecision{
				SelectedID: c.ID,
				Name:       c.Name,
				Role:       c.Role,
				Reason:     roleDec.Reason,
				Confidence: roleDec.Confidence,
				Source:     "heuristic",
			}
		}
	}

	// If no candidate directly matched role, return first candidate
	first := candidates[0]
	return &SubagentDecision{
		SelectedID: first.ID,
		Name:       first.Name,
		Role:       first.Role,
		Reason:     roleDec.Reason,
		Confidence: 0.85,
		Source:     "heuristic",
	}
}

type jevQuestion struct {
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

type jevRequest struct {
	State     string                 `json:"state"`
	Model     string                 `json:"model"`
	Questions map[string]jevQuestion `json:"questions"`
}

type jevAnswer struct {
	Type          string             `json:"type"`
	Choice        string             `json:"choice,omitempty"`
	Confidence    float64            `json:"confidence,omitempty"`
	Noul          float64            `json:"noul,omitempty"`
	Score         float64            `json:"score,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
}

type jevResponse struct {
	Model   string               `json:"model"`
	Answers map[string]jevAnswer `json:"answers"`
	Error   string               `json:"error,omitempty"`
}

// Route asks Jev to classify the goal/prompt and filters the given tool definitions
// to only the relevant tools. If Jev is not enabled, times out, or fails,
// it gracefully returns the original tools with no error so the agent continues normally.
func (r *Router) Route(ctx context.Context, prompt string, allTools []llm.ToolDefinition) ([]llm.ToolDefinition, *RouteDecision) {
	if strings.TrimSpace(prompt) == "" || len(allTools) == 0 {
		return allTools, nil
	}
	fallbackRoute := func() ([]llm.ToolDefinition, *RouteDecision) {
		if r.localEngine != nil {
			routed, dec := r.localEngine.Route(ctx, prompt, allTools)
			cat := "general"
			if dec != nil {
				cat = dec.Category
			}
			routed, dynCat := r.augmentWithDynamicSkills(prompt, routed, allTools)
			if dynCat != "" {
				cat = dynCat
				if dec != nil {
					dec.Category = dynCat
				}
			}
			r.recordRoute(cat, len(allTools), len(routed), len(prompt), 0)
			r.recordFeedback(prompt, cat, "local", dec, routed)
			return routed, dec
		}
		routed, category := HeuristicRoute(prompt, allTools)
		routed, dynCat := r.augmentWithDynamicSkills(prompt, routed, allTools)
		if dynCat != "" {
			category = dynCat
		}
		r.recordRoute(category, len(allTools), len(routed), len(prompt), 0)
		r.recordFeedback(prompt, category, "heuristic", nil, routed)
		return routed, nil
	}

	// Local Smart Decision: when the remote router is unavailable (no API key,
	// backing off after an error), classify locally with LocalDecisionEngine.
	if !r.IsEnabled() {
		return fallbackRoute()
	}
	start := time.Now()

	r.mu.RLock()
	apiKey := r.apiKey
	endpoint := r.endpoint
	r.mu.RUnlock()

	reqBody := jevRequest{
		State: prompt,
		Model: defaultModel,
		Questions: map[string]jevQuestion{
			"needs_tools": {
				Type:         "noul",
				Instructions: "Does this request require searching, reading, modifying, or executing tools on the codebase?",
			},
			"category": {
				Type:         "choice",
				Instructions: "What tool category is needed for this request? Consider file operations, terminal execution, version control, web browsing, skills, MCP servers, or all available tools.",
				Criteria: map[string]string{
					"explore": "Listing directory contents, exploring repository files, searching code, finding files by name or pattern",
					"read":    "Reading contents of specific code or configuration files",
					"modify":  "Creating, editing, or refactoring files or code",
					"execute": "Running terminal shell commands, scripts, builds, or tests",
					"git":     "Checking git status, diffs, branches, or version control",
					"web":     "Web browsing, visiting URLs, scraping websites, or interacting with web pages",
					"skills":  "Creating, loading, or managing agent skills, custom workflows, or specialized routines",
					"mcp":     "Using external Model Context Protocol (MCP) server tools, external APIs, or custom servers",
					"all":     "Complex, multi-step, or ambiguous tasks requiring all available tools and capabilities",
					"none":    "General conversational chat, answering questions, explaining code, without needing to run tools",
				},
			},
		},
	}

	jsonBytes, err := json.Marshal(reqBody)
	if err != nil {
		return allTools, nil
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewBuffer(jsonBytes))
	if err != nil {
		return allTools, nil
	}

	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := r.client.Do(httpReq)
	if err != nil {
		r.mu.Lock()
		r.disabledUntil = time.Now().Add(60 * time.Second)
		r.mu.Unlock()
		log.Printf("[jev-router] request error (local smart decision routing, remote backing off 60s): %v", err)
		return fallbackRoute()
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		r.mu.Lock()
		r.disabledUntil = time.Now().Add(60 * time.Second)
		r.mu.Unlock()
		respBytes, _ := io.ReadAll(resp.Body)
		log.Printf("[jev-router] API returned status %d: %s (local smart decision routing, remote backing off 60s)", resp.StatusCode, string(respBytes))
		return fallbackRoute()
	}

	var jevResp jevResponse
	if err := json.NewDecoder(resp.Body).Decode(&jevResp); err != nil {
		log.Printf("[jev-router] decode error (local smart decision routing): %v", err)
		return fallbackRoute()
	}

	needsTools := jevResp.Answers["needs_tools"].Noul
	catAnswer := jevResp.Answers["category"]
	category := strings.ToLower(strings.TrimSpace(catAnswer.Choice))
	confidence := catAnswer.Confidence

	decision := &RouteDecision{
		Category:   category,
		Confidence: confidence,
		NeedsTools: needsTools,
		Model:      jevResp.Model,
	}

	// 1. If Jev indicates with high confidence that no tools are needed, return empty list
	// so conversational replies don't consume tool schemas or trigger tool hallucinations.
	// Exception: when the prompt cites a registered tool by name, the user (or model)
	// explicitly wants that tool — route exactly those instead of nothing.
	if needsTools < 0.25 || category == "none" {
		// Never hand the model an empty toolset: it would hallucinate
		// capabilities from training data. Keep the universal set (plus any
		// explicitly cited tools) available even in chat-only turns.
		universal := filterToolsByCategory("none", prompt, allTools)
		if mentioned := explicitToolMentions(prompt, allTools); len(mentioned) > 0 {
			seen := map[string]bool{}
			for _, td := range universal {
				seen[td.Function.Name] = true
			}
			for _, td := range mentioned {
				if !seen[td.Function.Name] {
					universal = append(universal, td)
				}
			}
		}
		// Dynamic skills: a prompt naming an available skill must be able to
		// reach skill tools even when Jev classified the turn as chat.
		universal, dynCat := r.augmentWithDynamicSkills(prompt, universal, allTools)
		if dynCat != "" {
			category = dynCat
			decision.Category = dynCat
		}
		r.recordRoute(category, len(allTools), len(universal), len(prompt), time.Since(start))
		r.recordFeedback(prompt, category, "jev", decision, universal)
		return universal, decision
	}

	// 2. Filter tools according to Jev's chosen category
	filtered := filterToolsByCategory(category, prompt, allTools)
	if len(filtered) == 0 {
		routed, dynCat := r.augmentWithDynamicSkills(prompt, allTools, allTools)
		if dynCat != "" {
			category = dynCat
			decision.Category = dynCat
		}
		r.recordRoute(category, len(allTools), len(routed), len(prompt), time.Since(start))
		r.recordFeedback(prompt, category, "jev", decision, routed)
		return routed, decision
	}

	filtered, dynCat := r.augmentWithDynamicSkills(prompt, filtered, allTools)
	if dynCat != "" {
		category = dynCat
		decision.Category = dynCat
	}
	r.recordRoute(category, len(allTools), len(filtered), len(prompt), time.Since(start))
	r.recordFeedback(prompt, category, "jev", decision, filtered)
	return filtered, decision
}

// isBroadEngineeringPrompt returns true for multi-step specs, CRs, skill-driven
// engineering tasks, and action/continuation requests that must never be narrowed
// to explicit-mention or execute-only/read-only tool subsets.
func isBroadEngineeringPrompt(prompt string) bool {
	trimmed := strings.TrimSpace(prompt)
	if len(trimmed) > 350 {
		return true
	}
	lower := strings.ToLower(trimmed)
	for _, sig := range []string{
		"/skill:", "lanjutkan", "kerjakan", "porting",
	} {
		if strings.Contains(lower, sig) {
			return true
		}
	}
	if !strings.Contains(trimmed, "\n") {
		return false
	}
	for _, sig := range []string{
		"cr ", "cr:", "change request", "daftar pekerjaan", "## ",
		"integrasi", "tambahkan", "ubah",
		"go.mod", ".go", ".ts", ".js", ".py",
	} {
		if strings.Contains(lower, sig) {
			return true
		}
	}
	return false
}

// HeuristicRoute is "mini JEV": an offline keyword router used when the
// remote JEV classifier is unavailable (no API key, endpoint errors, or
// backing off). It scores keyword hits per category — English and
// Indonesian — then filters through filterToolsByCategory, so universal
// tools (coordination + computer-use) and explicitly cited tools behave
// exactly like the remote path. Returns the routed tools and the category.
func HeuristicRoute(prompt string, allTools []llm.ToolDefinition) ([]llm.ToolDefinition, string) {
	if isBroadEngineeringPrompt(prompt) {
		return filterToolsByCategory("all", prompt, allTools), "all"
	}
	// An explicit tool citation is the strongest signal there is.
	if mentioned := explicitToolMentions(prompt, allTools); len(mentioned) > 0 {
		return mentioned, "explicit-mention"
	}

	lower := strings.ToLower(prompt)

	// Desktop/screen intent keeps everything: screenshots need computer_*
	// (universal) and page captures want the browser_* set.
	for _, kw := range []string{"screenshot", "screen capture", "tangkapan layar", "my screen", "layar", "computer_"} {
		if strings.Contains(lower, kw) {
			return filterToolsByCategory("all", prompt, allTools), "all"
		}
	}

	score := map[string]int{}
	add := func(category string, weight int, keywords ...string) {
		for _, kw := range keywords {
			if strings.Contains(lower, kw) {
				score[category] += weight
			}
		}
	}
	add("git", 2, "git status", "git diff", "git log", "commit", "branch", "push", "pull request", "merge", "rebase", "staged", "untracked")
	add("execute", 2, "run ", "execute", "command", "terminal", "bash", "shell", "build", "compile", "install", "npm ", "yarn ", "bun ", "make ", "test suite", "jalankan", "build ", "script", "deploy")
	add("web", 2, "browser", " url", "http", "website", "navigate", "web page", "webpage", "scrape", "buka situs")
	add("skills", 2, "skill", "playbook", "workflow", "$")
	add("modify", 2, "write", "edit ", "refactor", "fix ", "implement", "create file", "rename", "update the file", "ubah", "buat file", "perbaiki", "tambahkan", "ganti ")
	add("explore", 2, "list files", "explore", "scan", "structure", "struktur", "find files", "search for", "cari file", "daftar file", "overview of the", "map of the", "what files")
	add("read", 2, "read ", "show contents", "open file", "what does the file", "explain the file", "baca ", "tampilkan isi")
	add("mcp", 2, "mcp", "mcp__")

	best, bestScore := "none", 0
	for category, sc := range score {
		if sc > bestScore {
			best, bestScore = category, sc
		}
	}
	return filterToolsByCategory(best, prompt, allTools), best
}

// explicitToolMentions returns the registered tools whose names appear
// verbatim (case-insensitive) in the prompt. Users and models cite tools by
// name to force their use; such citations override category filtering.
func explicitToolMentions(prompt string, allTools []llm.ToolDefinition) []llm.ToolDefinition {
	lower := strings.ToLower(prompt)
	if lower == "" {
		return nil
	}
	var out []llm.ToolDefinition
	for _, td := range allTools {
		name := strings.ToLower(strings.TrimSpace(td.Function.Name))
		if name != "" && strings.Contains(lower, name) {
			out = append(out, td)
		}
	}
	return out
}

// UniversalToolNames returns the tools that stay available in every
// routing outcome — coordination/workflow tools plus the native desktop
// control set (every input action is approval-gated in the agent, so
// always offering them is safe). Routing must never leave the model with
// no capabilities at all: a "general chat" classification that strips
// every tool makes the model hallucinate a toolset from training data.
func UniversalToolNames() []string {
	return []string{
		"todo", "update_tasks", "invoke_subagent", "task", "select_subagent",
		"get_subagent_output", "list_subagents", "ask",
		"schedule", "cancel_schedule", "list_schedules",
		"computer_screenshot", "computer_click", "computer_type",
		"computer_key", "computer_scroll", "computer_window_list",
		"board_create_task", "board_list_tasks", "board_get_task",
		"board_update_task", "board_delete_task", "board",
	}
}

func filterToolsByCategory(category string, prompt string, allTools []llm.ToolDefinition) []llm.ToolDefinition {
	if category == "all" {
		return allTools
	}

	// Base tool sets by category
	allowed := make(map[string]bool)
	lowerPrompt := strings.ToLower(prompt)

	// Universal workflow and task tools always active across all categories.
	for _, name := range UniversalToolNames() {
		allowed[name] = true
	}

	switch category {
	case "explore":
		// Tools for exploring, searching, listing repo contents
		for _, name := range []string{"index", "find", "glob", "search", "read_directory_files", "read", "web_fetch", "web_search", "load_skill", "skill", "call_skill", "run_skill", "invoke_skill", "list_skills", "python_eval", "python", "todo", "ask"} {
			allowed[name] = true
		}

	case "read":
		// Tools for reading specific files
		for _, name := range []string{"index", "read", "read_multiple", "read_directory_files", "web_fetch", "search", "find", "load_skill", "skill", "call_skill", "run_skill", "invoke_skill", "todo", "ask"} {
			allowed[name] = true
		}

	case "modify":
		// Tools for editing, writing, creating files
		for _, name := range []string{"index", "edit", "multiedit", "write", "read", "read_multiple", "search", "find", "git_status", "bash", "load_skill", "skill", "call_skill", "run_skill", "invoke_skill", "eval", "run_code", "python_eval", "python", "todo", "ask"} {
			allowed[name] = true
		}

	case "execute":
		// Tools for running commands, builds, tests
		for _, name := range []string{"bash", "background_shell", "task_output", "task_stop", "task_list", "read", "eval", "run_code", "python_eval", "python", "todo", "ask"} {
			allowed[name] = true
		}

	case "git":
		// Tools for version control
		for _, name := range []string{"git_status", "bash", "read", "todo", "ask"} {
			allowed[name] = true
		}

	case "web":
		// Tools for web & browser interactions: prefer fast web_fetch/web_search; browser_* for interactive
		for _, name := range []string{"web_fetch", "web_search", "browser_navigate", "browser_snapshot", "browser_click", "browser_type", "browser_key", "browser_scroll", "browser_screenshot", "browser_tabs", "browser_close", "read", "todo", "ask"} {
			allowed[name] = true
		}

	case "skills":
		// Tools for managing or creating agent skills
		for _, name := range []string{"create_skill", "load_skill", "skill", "call_skill", "run_skill", "invoke_skill", "list_skills", "read", "write", "todo", "ask"} {
			allowed[name] = true
		}

	case "board":
		// Tools for kanban and workflow task board management
		for _, name := range []string{"board_create_task", "board_list_tasks", "board_get_task", "board_update_task", "board_delete_task", "board", "todo", "ask"} {
			allowed[name] = true
		}

	case "mcp":
		// External MCP tools plus basics
		for _, name := range []string{"read", "todo", "ask"} {
			allowed[name] = true
		}
		for _, td := range allTools {
			if isMCPToolName(td.Function.Name) {
				allowed[td.Function.Name] = true
			}
		}

	case "none":
		// Chat-only classification: keep just the universal set so the model
		// retains baseline capabilities without the full schema cost.
		var uni []llm.ToolDefinition
		for _, td := range allTools {
			for _, name := range UniversalToolNames() {
				if td.Function.Name == name {
					uni = append(uni, td)
					break
				}
			}
		}
		return uni

	default:
		// Unknown or general: return all tools
		return allTools
	}

	var result []llm.ToolDefinition
	for _, td := range allTools {
		name := td.Function.Name
		isMcp := isMCPToolName(name)
		// Built-in matching category, or explicitly mentioned in prompt
		if allowed[name] || (lowerPrompt != "" && strings.Contains(lowerPrompt, strings.ToLower(name))) {
			result = append(result, td)
		} else if isMcp && (category == "modify" || category == "execute" || category == "explore" || category == "web" || category == "read") {
			result = append(result, td)
		}
	}
	return result
}

func isMCPToolName(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasPrefix(lower, "mcp_") ||
		strings.HasPrefix(lower, "mcp__") ||
		strings.HasPrefix(lower, "cordis_") ||
		strings.Contains(lower, "/") ||
		strings.Contains(lower, "exa") ||
		strings.Contains(lower, "figma") ||
		strings.Contains(lower, "jira") ||
		strings.Contains(lower, "atlassian") ||
		strings.Contains(lower, "confluence") ||
		strings.Contains(lower, "context7") ||
		strings.Contains(lower, "firecrawl")
}

// resolveAPIKey returns TYPESAFE_API_KEY from the process environment.
// Host apps configure the router explicitly (Router.SetAPIKey) from their own
// app settings; the env var remains as a fallback for headless use.
func resolveAPIKey() string {
	return strings.TrimSpace(os.Getenv("TYPESAFE_API_KEY"))
}
