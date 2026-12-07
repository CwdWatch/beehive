package core

import (
	"context"
	"math"
	"math/rand"
	"strings"
	"time"

	agent "github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/types"
)

type ProviderRetryPolicy struct {
	Enabled         bool
	MaxRetries      uint32
	BaseDelayMS     uint64
	MaxRetryDelayMS uint64
	MaxDelayMS      uint64
}

const UnboundedBackoffMS uint64 = math.MaxUint64

var DefaultProviderRetryPolicy = ProviderRetryPolicy{true, 3, 2000, 60000, UnboundedBackoffMS}

type ProviderRetryDelay struct {
	DelayMS      uint64
	RetryAfterMS uint64
	ExceedsCap   bool
}

const IncompleteReplyKind = "incomplete_reply"

func providerFailureDetails(m *agent.AssistantMessage) map[string]any {
	if m == nil {
		return nil
	}
	for _, d := range m.Diagnostics {
		if d.Kind == "provider_stream_failure" {
			if x, ok := d.Details.(map[string]any); ok {
				return x
			}
		}
	}
	return nil
}
func IsAgentLifecycleFailure(m *agent.AssistantMessage) bool {
	if m == nil {
		return false
	}
	for _, d := range m.Diagnostics {
		if d.Kind == "agent_lifecycle_failure" {
			return true
		}
	}
	return false
}
func IsContextOverflowFailure(m *agent.AssistantMessage, window uint64) bool {
	if m == nil {
		return false
	}
	message := *m
	if message.Content == nil {
		// Rust's assistant content is a Vec and serializes empty as [], not null.
		message.Content = []agent.AssistantContent{}
	}
	wire, ok := JSONRoundTrip[agent.AssistantMessage, types.AssistantMessage](message)
	if !ok {
		return false
	}
	if window == 0 {
		return ai.IsContextOverflow(&wire, nil)
	}
	return ai.IsContextOverflow(&wire, &window)
}
func IsUnsupportedToolFailure(m *agent.AssistantMessage) bool {
	if m == nil || ProviderStreamFailureStatus(m) != 404 || m.ErrorMessage == nil {
		return false
	}
	return strings.Contains(strings.ToLower(*m.ErrorMessage), "no endpoints found that support tool use")
}
func ProviderStreamFailureKind(m *agent.AssistantMessage) string {
	if d := providerFailureDetails(m); d != nil {
		v, _ := d["kind"].(string)
		return v
	}
	return ""
}
func ProviderStreamFailureRetryAfterMS(m *agent.AssistantMessage) uint64 {
	if d := providerFailureDetails(m); d != nil {
		switch v := d["retryAfterMs"].(type) {
		case float64:
			if v >= 0 {
				return uint64(v)
			}
		case uint64:
			return v
		case int:
			if v >= 0 {
				return uint64(v)
			}
		}
	}
	return 0
}
func ProviderStreamFailureStatus(m *agent.AssistantMessage) uint16 {
	if d := providerFailureDetails(m); d != nil {
		switch v := d["status"].(type) {
		case float64:
			if v >= 0 && v <= 65535 {
				return uint16(v)
			}
		case uint64:
			if v <= 65535 {
				return uint16(v)
			}
		case int:
			if v >= 0 && v <= 65535 {
				return uint16(v)
			}
		}
	}
	return 0
}
func HasProviderStreamFailure(m *agent.AssistantMessage) bool {
	return providerFailureDetails(m) != nil
}
func IsPermanentProviderFailureKind(kind string, retries uint32, status uint16) bool {
	switch kind {
	case "invalid_request":
		return status != 404
	case "refusal", "permission", "safety", "payment_required":
		return true
	case "auth", IncompleteReplyKind:
		return retries > 0
	}
	return false
}
func IncompleteReplyReason(m *agent.AssistantMessage, owesAnswer bool, window uint64) string {
	if m == nil || IsContextOverflowFailure(m, window) {
		return ""
	}
	visible := false
	for _, c := range m.Content {
		if c.Type == "toolCall" {
			return ""
		}
		if c.Type == "text" && c.Text != nil && strings.TrimSpace(c.Text.Text) != "" {
			visible = true
		}
	}
	if m.StopReason == agent.StopReasonLength {
		return "The model's reply was cut off at its output limit before it finished"
	}
	if m.StopReason == agent.StopReasonStop && owesAnswer && !visible {
		return "The model ended its reply with no visible answer"
	}
	return ""
}
func IncompleteReplyFailure(m agent.AssistantMessage, reason string) agent.AssistantMessage {
	m.StopReason = agent.StopReasonError
	m.ErrorMessage = &reason
	m.Diagnostics = append(m.Diagnostics, agent.AssistantMessageDiagnostic{Kind: "provider_stream_failure", Timestamp: m.Timestamp, Details: map[string]any{"kind": IncompleteReplyKind}})
	return m
}
func JitteredDelayMS(delay uint64, rand01 float64) uint64 {
	if rand01 < 0 {
		rand01 = 0
	}
	if rand01 > 1 {
		rand01 = 1
	}
	v := math.Round(float64(delay) * (1 + 0.2*(2*rand01-1)))
	if v >= float64(math.MaxUint64) {
		return math.MaxUint64
	}
	return uint64(v)
}
func RetryJitterRand01() float64 { return rand.Float64() }
func ProviderRetryDelayFor(attempt uint32, retryAfter uint64, hasRetryAfter bool, p ProviderRetryPolicy) ProviderRetryDelay {
	if hasRetryAfter && p.MaxRetryDelayMS > 0 && retryAfter > p.MaxRetryDelayMS {
		return ProviderRetryDelay{RetryAfterMS: retryAfter, ExceedsCap: true}
	}
	d := p.BaseDelayMS
	for i := uint32(1); i < attempt && d < p.MaxDelayMS; i++ {
		if d > math.MaxUint64/2 {
			d = math.MaxUint64
		} else {
			d *= 2
		}
	}
	if d > p.MaxDelayMS {
		d = p.MaxDelayMS
	}
	if hasRetryAfter && retryAfter > d {
		d = retryAfter
	}
	if d > 2147483647 {
		d = 2147483647
	}
	return ProviderRetryDelay{DelayMS: d}
}
func WithStopReasonAborted(m agent.AssistantMessage) agent.AssistantMessage {
	m.StopReason = agent.StopReasonAborted
	return m
}
func CompleteWithProviderRetry(ctx context.Context, p ProviderRetryPolicy, attempt func() (*agent.AssistantMessage, error)) (*agent.AssistantMessage, error) {
	retries := uint32(0)
	max := p.MaxRetries
	if !p.Enabled {
		max = 0
	}
	for {
		m, e := attempt()
		if e != nil {
			return nil, e
		}
		if m == nil {
			return nil, nil
		}
		if m.StopReason != agent.StopReasonError {
			return m, nil
		}
		if ctx.Err() != nil {
			return ptrAssistant(WithStopReasonAborted(*m)), nil
		}
		if retries >= max || IsAgentLifecycleFailure(m) || IsUnsupportedToolFailure(m) || IsPermanentProviderFailureKind(ProviderStreamFailureKind(m), retries, ProviderStreamFailureStatus(m)) {
			return m, nil
		}
		ra := ProviderStreamFailureRetryAfterMS(m)
		has := ra > 0
		delay := ProviderRetryDelayFor(retries+1, ra, has, p)
		if delay.ExceedsCap {
			return m, nil
		}
		wait := JitteredDelayMS(delay.DelayMS, RetryJitterRand01())
		timer := time.NewTimer(time.Duration(wait) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ptrAssistant(WithStopReasonAborted(*m)), nil
		case <-timer.C:
		}
		retries++
	}
}
func ptrAssistant(m agent.AssistantMessage) *agent.AssistantMessage { return &m }
