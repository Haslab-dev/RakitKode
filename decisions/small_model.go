package decisions

import (
	_ "embed"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// SmallModelVersion identifies the embedded Pandu-Micro model.
const SmallModelVersion = "pandu-micro"

//go:embed weights.bin
var embeddedWeightsBin []byte

type panduWeights struct {
	inputDim    int
	hiddenDim   int
	numCats     int
	numRoles    int
	numRisks    int
	temperature float32
	version     string
	vocabulary  []string
	categories  []string
	roles       []string
	risks       []string
	w1          []float32
	b1          []float32
	wCat        []float32
	bCat        []float32
	wTools      []float32
	bTools      float32
	wRole       []float32
	bRole       []float32
	wRisk       []float32
	bRisk       []float32
	wDelegate   []float32
	bDelegate   float32
}

var defaultWeights = mustParsePMW1(embeddedWeightsBin)

func mustParsePMW1(data []byte) *panduWeights {
	if len(data) < 28 || string(data[:4]) != "PMW1" {
		panic("decisions: invalid embedded weights.bin header")
	}
	off := 4
	readU32 := func() int {
		v := binary.LittleEndian.Uint32(data[off : off+4])
		off += 4
		return int(v)
	}
	readU16 := func() int {
		v := binary.LittleEndian.Uint16(data[off : off+2])
		off += 2
		return int(v)
	}
	readF32 := func() float32 {
		bits := binary.LittleEndian.Uint32(data[off : off+4])
		off += 4
		return math.Float32frombits(bits)
	}
	readStr := func() string {
		n := readU16()
		s := string(data[off : off+n])
		off += n
		return s
	}
	readStrList := func() []string {
		count := readU32()
		out := make([]string, count)
		for i := 0; i < count; i++ {
			out[i] = readStr()
		}
		return out
	}
	readF32Slice := func(n int) []float32 {
		out := make([]float32, n)
		for i := 0; i < n; i++ {
			out[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[off : off+4]))
			off += 4
		}
		return out
	}

	w := &panduWeights{
		inputDim:    readU32(),
		hiddenDim:   readU32(),
		numCats:     readU32(),
		numRoles:    readU32(),
		numRisks:    readU32(),
		temperature: readF32(),
		version:     readStr(),
		vocabulary:  readStrList(),
		categories:  readStrList(),
		roles:       readStrList(),
		risks:       readStrList(),
	}
	w.w1 = readF32Slice(w.hiddenDim * w.inputDim)
	w.b1 = readF32Slice(w.hiddenDim)
	w.wCat = readF32Slice(w.numCats * w.hiddenDim)
	w.bCat = readF32Slice(w.numCats)
	w.wTools = readF32Slice(w.hiddenDim)
	w.bTools = readF32()
	w.wRole = readF32Slice(w.numRoles * w.hiddenDim)
	w.bRole = readF32Slice(w.numRoles)
	w.wRisk = readF32Slice(w.numRisks * w.hiddenDim)
	w.bRisk = readF32Slice(w.numRisks)
	w.wDelegate = readF32Slice(w.hiddenDim)
	w.bDelegate = readF32()

	if off != len(data) {
		panic(fmt.Sprintf("decisions: weights.bin size mismatch (parsed %d, total %d)", off, len(data)))
	}
	return w
}

// FullDecision aggregates all multi-head decisions evaluated in a single forward pass.
type FullDecision struct {
	Category       string    `json:"category"`
	CategoryConf   float64   `json:"category_confidence"`
	Role           string    `json:"role"`
	RoleConf       float64   `json:"role_confidence"`
	NeedsTools     float64   `json:"needs_tools"`
	SafetyRisk     RiskLevel `json:"safety_risk"`
	RiskConf       float64   `json:"risk_confidence"`
	ShouldDelegate bool      `json:"should_delegate"`
	DelegateConf   float64   `json:"delegate_confidence"`
	LatencyUs      int64     `json:"latency_us"`
	Model          string    `json:"model"`
}

// SmallNeuralEngine performs sub-millisecond in-process neural inference
// for agent task routing, role determination, tool safety risk auditing,
// and delegation using weights trained via RLCD (Reinforcement Learning
// for Calibrated Decisions) in scripts/train_small_model.py.
// It has zero external dependencies, requires no local server/Ollama,
// and runs whenever Jev API key is missing or Jev API returns an error.
type SmallNeuralEngine struct {
	mu         sync.RWMutex
	w          *panduWeights
	vocabMap   map[string]int
	categories []string
	roles      []string
	risks      []string
	stats      SmallModelStats
}

// SmallModelStats tracks metrics for the small neural network inference.
type SmallModelStats struct {
	TotalInferences int            `json:"total_inferences"`
	CategoryCounts  map[string]int `json:"category_counts"`
	RoleCounts      map[string]int `json:"role_counts"`
	RiskCounts      map[string]int `json:"risk_counts"`
	AvgLatencyUs    float64        `json:"avg_latency_us"`
	totalLatencyUs  int64
}

// NewSmallNeuralEngine instantiates the embedded neural engine with compiled RLCD weights.
func NewSmallNeuralEngine() *SmallNeuralEngine {
	w := defaultWeights
	vMap := make(map[string]int, len(w.vocabulary))
	for i, word := range w.vocabulary {
		vMap[strings.ToLower(word)] = i
	}
	return &SmallNeuralEngine{
		w:          w,
		vocabMap:   vMap,
		categories: w.categories,
		roles:      w.roles,
		risks:      w.risks,
		stats: SmallModelStats{
			CategoryCounts: make(map[string]int),
			RoleCounts:     make(map[string]int),
			RiskCounts:     make(map[string]int),
		},
	}
}

// extractSalientContext isolates the command instruction from large context dumps (e.g. 50k+ char code/logs).
func extractSalientContext(text string) string {
	if len(text) <= 1024 {
		return text
	}
	var markers []string
	if strings.Contains(text, "```") {
		markers = append(markers, "__has_code_block__")
	}
	if strings.Contains(text, "panic:") || strings.Contains(text, "Traceback") || strings.Contains(text, "goroutine ") {
		markers = append(markers, "__has_stacktrace__")
	}
	if strings.Contains(text, "diff --git") {
		markers = append(markers, "__has_git_diff__")
	}

	// Strip fenced code blocks from the middle
	clean := text
	for {
		start := strings.Index(clean, "```")
		if start == -1 {
			break
		}
		end := strings.Index(clean[start+3:], "```")
		if end == -1 {
			clean = clean[:start]
			break
		}
		clean = clean[:start] + " " + clean[start+3+end+3:]
	}

	// Head & Tail instruction windowing
	headLimit := 512
	tailLimit := 512
	clean = strings.TrimSpace(clean)
	if len(clean) > (headLimit + tailLimit + 128) {
		clean = clean[:headLimit] + "\n" + clean[len(clean)-tailLimit:]
	}
	if len(markers) > 0 {
		clean += " " + strings.Join(markers, " ")
	}
	return clean
}

// ExtractFeatures converts raw prompt text into a normalized feature vector
// using deterministic FNV-1a hashing with context zoning and sub-linear dampening.
func (s *SmallNeuralEngine) ExtractFeatures(text string) []float32 {
	salient := extractSalientContext(text)
	vec := make([]float32, s.w.inputDim)
	lower := strings.ToLower(salient)
	words := strings.Fields(lower)

	// 1. Vocabulary keyword presence with sub-linear count dampening: 1.0 + ln(1 + count)
	for i, w := range s.w.vocabulary {
		if isWordMatch(lower, w) {
			count := strings.Count(lower, w)
			weight := 1.0 + math.Log(1.0+float64(count))
			vec[i] += float32(1.5 * weight)
		}
	}

	// 2. Character trigram + word bigram hashing into remaining slots
	offset := len(s.w.vocabulary)
	numHashSlots := s.w.inputDim - offset
	if numHashSlots > 0 {
		for _, w := range words {
			runes := []rune(w)
			if len(runes) >= 3 {
				for j := 0; j <= len(runes)-3; j++ {
					tri := string(runes[j : j+3])
					h := fnv1aHash(tri) % uint32(numHashSlots)
					vec[offset+int(h)] += 0.5
				}
			}
		}
		for j := 0; j < len(words)-1; j++ {
			bg := "b:" + words[j] + " " + words[j+1]
			hb := fnv1aHash(bg) % uint32(numHashSlots)
			vec[offset+int(hb)] += 0.5
		}
	}

	// 3. L2 Normalization
	var sumSq float64
	for _, v := range vec {
		sumSq += float64(v * v)
	}
	norm := float32(math.Sqrt(sumSq))
	if norm > 1e-6 {
		for i := range vec {
			vec[i] /= norm
		}
	}

	return vec
}

// ForwardRLCD computes the multi-head neural forward pass with RLCD temperature scaling.
func (s *SmallNeuralEngine) ForwardRLCD(x []float32) (catProbs []float32, needsTools float32, roleProbs []float32, riskProbs []float32, delegateProb float32) {
	w := s.w
	inDim := w.inputDim
	hidDim := w.hiddenDim

	h1 := make([]float32, hidDim)
	for i := 0; i < hidDim; i++ {
		sum := w.b1[i]
		row := w.w1[i*inDim : (i+1)*inDim]
		for j := 0; j < inDim; j++ {
			sum += row[j] * x[j]
		}
		if sum > 0 {
			h1[i] = sum
		}
	}

	temp := w.temperature
	if temp <= 0 {
		temp = 1.0
	}

	// 1. Category Head
	catLogits := make([]float32, w.numCats)
	for i := 0; i < w.numCats; i++ {
		sum := w.bCat[i]
		row := w.wCat[i*hidDim : (i+1)*hidDim]
		for j := 0; j < hidDim; j++ {
			sum += row[j] * h1[j]
		}
		catLogits[i] = sum / temp
	}
	catProbs = softmaxF32(catLogits)

	// 2. NeedsTools Head: 1 sigmoid output
	toolsLogit := w.bTools
	for j := 0; j < hidDim; j++ {
		toolsLogit += w.wTools[j] * h1[j]
	}
	needsTools = sigmoidF32(toolsLogit / temp)

	// 3. Role Head
	roleLogits := make([]float32, w.numRoles)
	for i := 0; i < w.numRoles; i++ {
		sum := w.bRole[i]
		row := w.wRole[i*hidDim : (i+1)*hidDim]
		for j := 0; j < hidDim; j++ {
			sum += row[j] * h1[j]
		}
		roleLogits[i] = sum / temp
	}
	roleProbs = softmaxF32(roleLogits)

	// 4. Safety Risk Head: 3 classes (safe, medium, critical)
	riskLogits := make([]float32, w.numRisks)
	for i := 0; i < w.numRisks; i++ {
		sum := w.bRisk[i]
		row := w.wRisk[i*hidDim : (i+1)*hidDim]
		for j := 0; j < hidDim; j++ {
			sum += row[j] * h1[j]
		}
		riskLogits[i] = sum / temp
	}
	riskProbs = softmaxF32(riskLogits)

	// 5. Delegation Head: 1 sigmoid output
	delLogit := w.bDelegate
	for j := 0; j < hidDim; j++ {
		delLogit += w.wDelegate[j] * h1[j]
	}
	delegateProb = sigmoidF32(delLogit / temp)

	return catProbs, needsTools, roleProbs, riskProbs, delegateProb
}

// Forward maintains backward compatibility for callers expecting the original 3 heads.
func (s *SmallNeuralEngine) Forward(x []float32) (catProbs []float32, needsTools float32, roleProbs []float32) {
	catProbs, needsTools, roleProbs, _, _ = s.ForwardRLCD(x)
	return catProbs, needsTools, roleProbs
}

// PredictCategory routes an agent turn into a tool category with confidence and needsTools score.
func (s *SmallNeuralEngine) PredictCategory(prompt string) (category string, confidence float64, needsTools float64) {
	start := time.Now()
	x := s.ExtractFeatures(prompt)
	catProbs, nt, _, _, _ := s.ForwardRLCD(x)

	bestIdx := 0
	var maxProb float32 = -1.0
	for i, p := range catProbs {
		if p > maxProb {
			maxProb = p
			bestIdx = i
		}
	}

	cat := s.categories[bestIdx]
	conf := float64(maxProb)
	dur := time.Since(start)

	s.mu.Lock()
	s.stats.TotalInferences++
	s.stats.CategoryCounts[cat]++
	us := dur.Microseconds()
	s.stats.totalLatencyUs += us
	s.stats.AvgLatencyUs = float64(s.stats.totalLatencyUs) / float64(s.stats.TotalInferences)
	s.mu.Unlock()

	return cat, conf, float64(nt)
}

// PredictRole predicts the specialist sub-agent role (coder, researcher, reviewer, debugger, devops).
func (s *SmallNeuralEngine) PredictRole(task string) (role string, confidence float64) {
	start := time.Now()
	x := s.ExtractFeatures(task)
	_, _, roleProbs, _, _ := s.ForwardRLCD(x)

	bestIdx := 0
	var maxProb float32 = -1.0
	for i, p := range roleProbs {
		if p > maxProb {
			maxProb = p
			bestIdx = i
		}
	}

	r := s.roles[bestIdx]
	dur := time.Since(start)

	s.mu.Lock()
	s.stats.TotalInferences++
	s.stats.RoleCounts[r]++
	us := dur.Microseconds()
	s.stats.totalLatencyUs += us
	if s.stats.TotalInferences > 0 {
		s.stats.AvgLatencyUs = float64(s.stats.totalLatencyUs) / float64(s.stats.TotalInferences)
	}
	s.mu.Unlock()

	return r, float64(maxProb)
}

// PredictSafetyRisk predicts the execution safety risk level (safe, medium, critical).
func (s *SmallNeuralEngine) PredictSafetyRisk(commandOrPrompt string) (riskLevel RiskLevel, confidence float64) {
	x := s.ExtractFeatures(commandOrPrompt)
	_, _, _, riskProbs, _ := s.ForwardRLCD(x)

	bestIdx := 0
	var maxProb float32 = -1.0
	for i, p := range riskProbs {
		if p > maxProb {
			maxProb = p
			bestIdx = i
		}
	}

	raw := s.risks[bestIdx]
	switch raw {
	case "critical":
		riskLevel = RiskCritical
	case "medium":
		riskLevel = RiskMedium
	default:
		riskLevel = RiskSafe
	}

	s.mu.Lock()
	if s.stats.RiskCounts == nil {
		s.stats.RiskCounts = make(map[string]int)
	}
	s.stats.RiskCounts[string(riskLevel)]++
	s.mu.Unlock()

	return riskLevel, float64(maxProb)
}

// PredictDelegation predicts whether a task warrants sub-agent delegation.
func (s *SmallNeuralEngine) PredictDelegation(task string) (shouldDelegate bool, confidence float64) {
	x := s.ExtractFeatures(task)
	_, _, _, _, delProb := s.ForwardRLCD(x)
	conf := float64(delProb)
	return conf >= 0.5, conf
}

// PredictFullDecision evaluates all 5 RLCD decision heads in a single forward pass (<40 µs).
func (s *SmallNeuralEngine) PredictFullDecision(prompt string) FullDecision {
	start := time.Now()
	x := s.ExtractFeatures(prompt)
	catProbs, nt, roleProbs, riskProbs, delProb := s.ForwardRLCD(x)

	// 1. Best category
	bestCatIdx := 0
	var maxCatProb float32 = -1.0
	for i, p := range catProbs {
		if p > maxCatProb {
			maxCatProb = p
			bestCatIdx = i
		}
	}

	// 2. Best role
	bestRoleIdx := 0
	var maxRoleProb float32 = -1.0
	for i, p := range roleProbs {
		if p > maxRoleProb {
			maxRoleProb = p
			bestRoleIdx = i
		}
	}

	// 3. Best risk
	bestRiskIdx := 0
	var maxRiskProb float32 = -1.0
	for i, p := range riskProbs {
		if p > maxRiskProb {
			maxRiskProb = p
			bestRiskIdx = i
		}
	}

	rawRisk := s.risks[bestRiskIdx]
	var riskLevel RiskLevel
	switch rawRisk {
	case "critical":
		riskLevel = RiskCritical
	case "medium":
		riskLevel = RiskMedium
	default:
		riskLevel = RiskSafe
	}

	dur := time.Since(start)

	return FullDecision{
		Category:       s.categories[bestCatIdx],
		CategoryConf:   float64(maxCatProb),
		Role:           s.roles[bestRoleIdx],
		RoleConf:       float64(maxRoleProb),
		NeedsTools:     float64(nt),
		SafetyRisk:     riskLevel,
		RiskConf:       float64(maxRiskProb),
		ShouldDelegate: delProb >= 0.5,
		DelegateConf:   float64(delProb),
		LatencyUs:      dur.Microseconds(),
		Model:          SmallModelVersion,
	}
}

// GetStats returns inference count and latency telemetry.
func (s *SmallNeuralEngine) GetStats() SmallModelStats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := s.stats
	cp.CategoryCounts = make(map[string]int, len(s.stats.CategoryCounts))
	for k, v := range s.stats.CategoryCounts {
		cp.CategoryCounts[k] = v
	}
	cp.RoleCounts = make(map[string]int, len(s.stats.RoleCounts))
	for k, v := range s.stats.RoleCounts {
		cp.RoleCounts[k] = v
	}
	cp.RiskCounts = make(map[string]int, len(s.stats.RiskCounts))
	for k, v := range s.stats.RiskCounts {
		cp.RiskCounts[k] = v
	}
	return cp
}

// Helper mathematical functions in float32
func softmaxF32(logits []float32) []float32 {
	var maxVal float32 = -1e9
	for _, v := range logits {
		if v > maxVal {
			maxVal = v
		}
	}
	probs := make([]float32, len(logits))
	var sum float32
	for i, v := range logits {
		e := float32(math.Exp(float64(v - maxVal)))
		probs[i] = e
		sum += e
	}
	if sum > 0 {
		for i := range probs {
			probs[i] /= sum
		}
	}
	return probs
}

func sigmoidF32(x float32) float32 {
	if x > 15 {
		return 1.0
	}
	if x < -15 {
		return 0.0
	}
	return float32(1.0 / (1.0 + math.Exp(-float64(x))))
}

func fnv1aHash(s string) uint32 {
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

func isWordMatch(text, word string) bool {
	if strings.Contains(word, " ") {
		return strings.Contains(text, word)
	}
	idx := strings.Index(text, word)
	for idx != -1 {
		startOk := idx == 0 || !isAlphaNumByte(text[idx-1])
		endIdx := idx + len(word)
		endOk := endIdx == len(text) || !isAlphaNumByte(text[endIdx])
		if startOk && endOk {
			return true
		}
		next := strings.Index(text[idx+1:], word)
		if next == -1 {
			break
		}
		idx += 1 + next
	}
	return false
}

func isAlphaNumByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}
