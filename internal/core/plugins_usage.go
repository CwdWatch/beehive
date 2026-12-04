package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const planUsageCacheTTL = 60 * time.Second

type PlanUsage struct {
	FiveHourUsedPercent *float64 `json:"five_hour_used_percent"`
	WeeklyUsedPercent   *float64 `json:"weekly_used_percent"`
	FiveHourResetsAt    *string  `json:"five_hour_resets_at"`
	WeeklyResetsAt      *string  `json:"weekly_resets_at"`
}
type PlanUsageSource struct{ AgentDir string }

func NewPlanUsageSource(agentDir string) *PlanUsageSource {
	return &PlanUsageSource{AgentDir: agentDir}
}

type usageCacheValue struct {
	at    time.Time
	value *PlanUsage
}

var planUsageCache = struct {
	sync.Mutex
	m map[string]usageCacheValue
}{m: map[string]usageCacheValue{}}

func (s *PlanUsageSource) Usage(provider string) (*PlanUsage, error) {
	if provider != "anthropic" && provider != "openai-codex" {
		return nil, nil
	}
	key := s.AgentDir + "|" + provider
	planUsageCache.Lock()
	if c, ok := planUsageCache.m[key]; ok && time.Since(c.at) < planUsageCacheTTL {
		planUsageCache.Unlock()
		return c.value, nil
	}
	planUsageCache.Unlock()
	raw, e := os.ReadFile(filepath.Join(s.AgentDir, "auth.json"))
	if e != nil {
		return nil, nil
	}
	var creds map[string]json.RawMessage
	if e = json.Unmarshal(raw, &creds); e != nil {
		return nil, fmt.Errorf("read auth store: %w", e)
	}
	var cred struct {
		Type      string  `json:"type"`
		Access    string  `json:"access"`
		AccountID *string `json:"accountId"`
	}
	if e = json.Unmarshal(creds[provider], &cred); e != nil || cred.Type != "oauth" || cred.Access == "" {
		return nil, nil
	}
	url := "https://api.anthropic.com/api/oauth/usage"
	if provider == "openai-codex" {
		url = "https://chatgpt.com/backend-api/wham/usage"
	}
	req, e := http.NewRequest(http.MethodGet, url, nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Authorization", "Bearer "+cred.Access)
	if provider == "anthropic" {
		req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	} else if cred.AccountID != nil {
		req.Header.Set("chatgpt-account-id", *cred.AccountID)
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, e := client.Do(req)
	if e != nil {
		return nil, fmt.Errorf("%s usage request failed: %w", provider, e)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s usage request returned HTTP %s", provider, resp.Status)
	}
	b, e := io.ReadAll(resp.Body)
	if e != nil {
		return nil, e
	}
	var body map[string]any
	if e = json.Unmarshal(b, &body); e != nil {
		return nil, fmt.Errorf("usage response is not JSON: %w", e)
	}
	var u *PlanUsage
	if provider == "anthropic" {
		u = parseAnthropicUsage(body)
	} else {
		u = parseCodexUsage(body)
	}
	planUsageCache.Lock()
	planUsageCache.m[key] = usageCacheValue{time.Now(), u}
	planUsageCache.Unlock()
	return u, nil
}
func parseAnthropicUsage(b map[string]any) *PlanUsage {
	u := &PlanUsage{}
	get := func(k string) (*float64, *string) {
		v, ok := b[k].(map[string]any)
		if !ok {
			return nil, nil
		}
		var n *float64
		if x, ok := v["utilization"].(float64); ok {
			n = &x
		}
		var s *string
		if x, ok := v["resets_at"].(string); ok {
			s = &x
		}
		return n, s
	}
	u.FiveHourUsedPercent, u.FiveHourResetsAt = get("five_hour")
	u.WeeklyUsedPercent, u.WeeklyResetsAt = get("seven_day")
	return u
}
func parseCodexUsage(b map[string]any) *PlanUsage {
	u := &PlanUsage{}
	limit, _ := b["rate_limit"].(map[string]any)
	for _, k := range []string{"primary_window", "secondary_window"} {
		w, ok := limit[k].(map[string]any)
		if !ok {
			continue
		}
		used, _ := w["used_percent"].(float64)
		seconds, _ := w["limit_window_seconds"].(float64)
		var up *float64
		if _, ok := w["used_percent"].(float64); ok {
			up = &used
		}
		var rp *string
		if x, ok := w["reset_at"].(float64); ok {
			v := time.Unix(int64(x), 0).UTC().Format("2006-01-02T15:04:05Z")
			rp = &v
		}
		if seconds == 0 || seconds > 18000 {
			u.WeeklyUsedPercent = up
			u.WeeklyResetsAt = rp
		} else {
			u.FiveHourUsedPercent = up
			u.FiveHourResetsAt = rp
		}
	}
	return u
}
