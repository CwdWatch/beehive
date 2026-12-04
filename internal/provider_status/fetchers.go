package provider_status

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const requestTimeout = 4 * time.Second

type AnthropicProfile struct {
	Email, Plan *string
	Details     []Detail
}
type APIAccount struct {
	Balance *Balance
	Details []Detail
}

func detail(label, value string) Detail { return Detail{Label: label, Value: value} }
func getJSON(ctx context.Context, url, token, beta string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if beta != "" {
		req.Header.Set("anthropic-beta", beta)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return nil, fmt.Errorf("The login was rejected (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("The provider answered HTTP %d", resp.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("The answer is not JSON: %w", err)
	}
	return body, nil
}
func nested(m map[string]any, path ...string) any {
	var v any = m
	for _, k := range path {
		obj, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = obj[k]
	}
	return v
}
func text(m map[string]any, path ...string) *string {
	v, ok := nested(m, path...).(string)
	if !ok {
		return nil
	}
	return &v
}
func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case json.Number:
		f, e := n.Float64()
		return f, e == nil
	case string:
		f, e := strconv.ParseFloat(n, 64)
		return f, e == nil
	}
	return 0, false
}
func ParseAnthropicProfile(body map[string]any) AnthropicProfile {
	p := AnthropicProfile{Email: text(body, "account", "email"), Plan: text(body, "organization", "plan_display_name")}
	if p.Plan == nil {
		p.Plan = text(body, "organization", "organization_type")
	}
	for _, item := range []struct{ k, l string }{{"rate_limit_tier", "Rate-limit tier"}, {"subscription_status", "Subscription"}} {
		if v := text(body, "organization", item.k); v != nil {
			p.Details = append(p.Details, detail(item.l, *v))
		}
	}
	if v, ok := nested(body, "organization", "has_extra_usage_enabled").(bool); ok {
		x := "off"
		if v {
			x = "on"
		}
		p.Details = append(p.Details, detail("Extra usage", x))
	}
	return p
}
func ParseDeepseek(body map[string]any) APIAccount {
	a := APIAccount{}
	infos, _ := nested(body, "balance_infos").([]any)
	var info map[string]any
	for _, v := range infos {
		m, _ := v.(map[string]any)
		if m != nil && m["currency"] == "USD" {
			info = m
			break
		}
	}
	if info == nil && len(infos) > 0 {
		info, _ = infos[0].(map[string]any)
	}
	if info != nil {
		currency, _ := info["currency"].(string)
		if currency == "" {
			currency = "USD"
		}
		if n, ok := number(info["total_balance"]); ok {
			a.Balance = &Balance{Amount: n, Currency: currency}
		}
		if n, ok := number(info["granted_balance"]); ok && n > 0 {
			a.Details = append(a.Details, detail("Granted", fmt.Sprintf("%.2f", n)))
		}
	}
	if body["is_available"] == false {
		a.Details = append(a.Details, detail("API", "balance too low to call the API"))
	}
	return a
}
func ParseOrcarouter(body map[string]any) APIAccount {
	free := 0.0
	credits, _ := body["free_credit"].([]any)
	for _, v := range credits {
		m, _ := v.(map[string]any)
		if n, ok := number(m["balance_usd"]); ok {
			free += n
		}
	}
	a := APIAccount{}
	if paid, ok := number(body["paid_balance"]); ok {
		a.Balance = &Balance{Amount: paid + free, Currency: "USD"}
	}
	if free > 0 {
		a.Details = append(a.Details, detail("Free credit", fmt.Sprintf("%.2f", free)))
	}
	return a
}
func ParseOpenrouter(body map[string]any) APIAccount {
	data, _ := body["data"].(map[string]any)
	if data == nil {
		data = body
	}
	a := APIAccount{}
	if n, ok := number(data["limit_remaining"]); ok {
		a.Balance = &Balance{Amount: n, Currency: "USD"}
	}
	if n, ok := number(data["usage"]); ok {
		a.Details = append(a.Details, detail("Spent", fmt.Sprintf("%.2f", n)))
	}
	if a.Balance == nil {
		a.Details = append(a.Details, detail("Spend limit", "none"))
	}
	if data["is_free_tier"] == true {
		a.Details = append(a.Details, detail("Tier", "free"))
	}
	return a
}
func APIKeyAccount(ctx context.Context, provider, key string) (*APIAccount, error) {
	endpoints := map[string]string{"deepseek": "https://api.deepseek.com/user/balance", "orcarouter": "https://api.orcarouter.ai/v1/balance", "openrouter": "https://openrouter.ai/api/v1/key", "openai": "https://api.openai.com/v1/models"}
	url, ok := endpoints[strings.ToLower(provider)]
	if !ok {
		return nil, nil
	}
	body, err := getJSON(ctx, url, key, "")
	if err != nil {
		return nil, err
	}
	a := APIAccount{}
	switch provider {
	case "deepseek":
		a = ParseDeepseek(body)
	case "orcarouter":
		a = ParseOrcarouter(body)
	case "openrouter":
		a = ParseOpenrouter(body)
	}
	return &a, nil
}
