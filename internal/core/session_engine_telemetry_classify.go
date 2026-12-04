package core

import "strings"

// ProviderCategory maps known providers into stable telemetry categories.
func ProviderCategory(provider *string) string {
	if provider == nil {
		return "unknown"
	}
	p := strings.ToLower(*provider)
	for _, c := range []string{"anthropic", "openai", "google", "openrouter", "bedrock", "vertex", "mistral", "groq", "xai"} {
		if strings.Contains(p, c) {
			return c
		}
	}
	return "custom"
}

// ModelCategory groups common model families for telemetry.
func ModelCategory(model string) string {
	m := strings.ToLower(model)
	for _, c := range []string{"claude", "gpt", "o1", "o3", "o4", "gemini", "glm", "kimi", "qwen", "deepseek", "llama", "mistral"} {
		if strings.Contains(m, c) {
			return c
		}
	}
	return "custom"
}
func telemetryNear(s, a, b string) bool {
	for start := 0; start < len(s); {
		i := strings.Index(s[start:], a)
		if i < 0 {
			return false
		}
		i += start
		rest := s[i+len(a):]
		j := strings.Index(rest, b)
		if j >= 0 && j <= 1 {
			return true
		}
		start = i + len(a)
	}
	return false
}
func telemetryInOrder(s, a, b string) bool {
	i := strings.Index(s, a)
	return i >= 0 && strings.Contains(s[i+len(a):], b)
}
func telemetry5xx(s string) bool {
	for i := 0; i+2 < len(s); i++ {
		if s[i] >= '5' && s[i] <= '5' && s[i+1] >= '0' && s[i+1] <= '9' && s[i+2] >= '0' && s[i+2] <= '9' && (i == 0 || s[i-1] < '0' || s[i-1] > '9') && (i+3 == len(s) || s[i+3] < '0' || s[i+3] > '9') {
			return true
		}
	}
	return false
}

// ErrorCategory safely categorizes a model error for telemetry.
func ErrorCategory(errorText string) string {
	e := strings.ToLower(errorText)
	for _, needle := range []string{"auth", "credential", "unauthori", "forbidden", "401", "403"} {
		if strings.Contains(e, needle) {
			return "authentication"
		}
	}
	if telemetryNear(e, "api", "key") {
		return "authentication"
	}
	if strings.Contains(e, "429") || telemetryNear(e, "rate", "limit") || strings.Contains(e, "quota") {
		return "rate_limit"
	}
	if strings.Contains(e, "timeout") || strings.Contains(e, "timed out") {
		return "timeout"
	}
	if strings.Contains(e, "context") || telemetryInOrder(e, "token", "limit") || strings.Contains(e, "too long") || telemetryInOrder(e, "maximum", "length") {
		return "context_limit"
	}
	for _, n := range []string{"network", "socket", "connection", "fetch"} {
		if strings.Contains(e, n) {
			return "network"
		}
	}
	if telemetry5xx(e) || strings.Contains(e, "overload") || strings.Contains(e, "unavailable") {
		return "provider_unavailable"
	}
	return "other"
}
