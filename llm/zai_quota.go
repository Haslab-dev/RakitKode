package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ZAIQuotaStatus holds usage quota percentages for a Z.AI GLM Coding Plan account.
type ZAIQuotaStatus struct {
	Available     bool    `json:"available"`
	Level         string  `json:"level,omitempty"`       // lite | pro | max
	FiveHourPct   float64 `json:"five_hour_pct"`         // 0..100
	WeeklyPct     float64 `json:"weekly_pct"`            // 0..100
	TimeLimitPct  float64 `json:"time_limit_pct"`        // 0..100 (MCP/web search quota)
	FiveHourReset string  `json:"five_hour_reset,omitempty"`
	Error         string  `json:"error,omitempty"`
}

// IsZAICodingPlan reports whether the base URL or provider name belongs to Z.AI / BigModel.
func IsZAICodingPlan(baseURL, providerName string) bool {
	u := strings.ToLower(baseURL)
	n := strings.ToLower(providerName)
	return strings.Contains(u, "api.z.ai") ||
		strings.Contains(u, "bigmodel.cn") ||
		strings.Contains(n, "z.ai") ||
		strings.Contains(n, "zai")
}

// ActiveZAIQuotaEndpoint returns the quota monitor URL for the currently active
// provider if it is a Z.AI / BigModel Coding Plan endpoint, or "" otherwise.
func (c *LLMClient) ActiveZAIQuotaEndpoint() (endpoint string, apiKey string, ok bool) {
	c.mu.RLock()
	baseURL := c.baseURL
	key := c.apiKey
	pid := c.providerID
	var pName string
	for _, p := range c.profiles {
		if p.ID == pid {
			pName = p.Name
			if baseURL == "" {
				baseURL = p.BaseURL
			}
			if key == "" {
				key = p.APIKey
			}
			break
		}
	}
	c.mu.RUnlock()

	if key == "" || !IsZAICodingPlan(baseURL, pName) {
		return "", "", false
	}
	if strings.Contains(strings.ToLower(baseURL), "bigmodel.cn") {
		return "https://open.bigmodel.cn/api/monitor/usage/quota/limit", key, true
	}
	return "https://api.z.ai/api/monitor/usage/quota/limit", key, true
}

// FetchZAIQuota queries the Z.AI Coding Plan quota monitor endpoint for the
// currently active provider.
func (c *LLMClient) FetchZAIQuota(ctx context.Context) (ZAIQuotaStatus, error) {
	endpoint, key, ok := c.ActiveZAIQuotaEndpoint()
	if !ok {
		return ZAIQuotaStatus{}, nil
	}
	return fetchZAIQuotaFromURL(ctx, endpoint, key)
}

func fetchZAIQuotaFromURL(ctx context.Context, endpoint, apiKey string) (ZAIQuotaStatus, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ZAIQuotaStatus{Error: err.Error()}, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")

	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return ZAIQuotaStatus{Error: err.Error()}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return ZAIQuotaStatus{Error: err.Error()}, err
	}
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("quota HTTP %d", resp.StatusCode)
		return ZAIQuotaStatus{Error: err.Error()}, err
	}

	var raw struct {
		Data struct {
			Level  string `json:"level"`
			Limits []struct {
				Type          string  `json:"type"`
				Unit          int     `json:"unit"`
				Number        int     `json:"number"`
				Percentage    float64 `json:"percentage"`
				NextResetTime int64   `json:"nextResetTime"`
			} `json:"limits"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return ZAIQuotaStatus{Error: err.Error()}, err
	}

	st := ZAIQuotaStatus{
		Available: true,
		Level:     raw.Data.Level,
	}
	for _, l := range raw.Data.Limits {
		switch strings.ToUpper(l.Type) {
		case "TOKENS_LIMIT":
			// Unit 3 / number 5 = 5-hour rolling window; unit 6 / number 1 = weekly window
			if l.Unit == 6 || (l.Unit == 3 && l.Number >= 24) {
				st.WeeklyPct = l.Percentage
			} else {
				st.FiveHourPct = l.Percentage
				if l.NextResetTime > 0 {
					t := time.UnixMilli(l.NextResetTime)
					if rem := time.Until(t); rem > 0 {
						st.FiveHourReset = rem.Truncate(time.Minute).String()
					}
				}
			}
		case "TIME_LIMIT":
			st.TimeLimitPct = l.Percentage
		}
	}
	return st, nil
}
