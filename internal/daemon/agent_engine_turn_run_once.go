package daemon

import (
	"context"
	"sync/atomic"
	"time"
)

// ProviderBlockActions captures plugin suppression and recovery instructions.
type ProviderBlockActions struct {
	HideReply  bool    `json:"hide_reply"`
	Prompt     *string `json:"prompt,omitempty"`
	HidePrompt bool    `json:"hide_prompt"`
	ReportTo   *string `json:"report_to,omitempty"`
}

// ProviderBlockDiagnostic extracts refusal/safety kind from stream diagnostics.
func ProviderBlockDiagnostic(stopReason string, hasError bool, diagnostics []map[string]any) string {
	if stopReason != "stop" || hasError {
		return ""
	}
	for _, d := range diagnostics {
		if d["kind"] != "provider_stream_failure" {
			continue
		}
		details, _ := d["details"].(map[string]any)
		kind, _ := details["kind"].(string)
		if kind == "refusal" || kind == "safety" {
			return kind
		}
	}
	return ""
}

// ClaimProviderBlockRecovery claims at most one plugin recovery per run.
func ClaimProviderBlockRecovery(kind string, claimed *atomic.Bool) bool {
	return (kind == "refusal" || kind == "safety") && claimed.CompareAndSwap(false, true)
}

// RetryRunner retries an operation with bounded exponential delay and cancellation.
type RetryRunner struct {
	MaxAttempts  uint32
	InitialDelay time.Duration
	MaxDelay     time.Duration
}

// Run invokes attempt starting at one and returns the final value/error.
func (r RetryRunner) Run(ctx context.Context, attempt func(uint32) error, retryable func(error) bool) error {
	max := r.MaxAttempts
	if max == 0 {
		max = 1
	}
	delay := r.InitialDelay
	for n := uint32(1); ; n++ {
		err := attempt(n)
		if err == nil || n >= max || retryable == nil || !retryable(err) {
			return err
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		if r.MaxDelay > 0 && delay > r.MaxDelay/2 {
			delay = r.MaxDelay
		} else {
			delay *= 2
		}
	}
}
