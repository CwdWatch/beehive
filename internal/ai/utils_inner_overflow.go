package ai

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
	"regexp"
	"sync"
)

var overflowOnce sync.Once
var overflowRegex []*regexp.Regexp
var nonOverflowRegex []*regexp.Regexp

func initOverflowPatterns() {
	overflowOnce.Do(func() {
		patterns := []string{`prompt is too long`, `request_too_large`, `input is too long for requested model`, `exceeds the context window`, `(?i)input token count.*exceeds the maximum`, `(?i)maximum prompt length is \d+`, `(?i)reduce the length of the messages`, `(?i)maximum context length is \d+ tokens`, `(?i)exceeds the model's maximum context length`, `(?i)exceeds the limit of \d+`, `(?i)exceeds the available context size`, `(?i)greater than the context length`, `(?i)context window exceeds limit`, `(?i)exceeded model token limit`, `(?i)too large for model with \d+ maximum context length`, `(?i)model_context_window_exceeded`, `(?i)combined input and output tokens`, `(?i)accepts at most \d+ combined`, `(?i)reduce the input length or requested output length`, `(?i)prompt too long; exceeded (?:max )?context length`, `(?i)context[_ ]length[_ ]exceeded`, `(?i)too many tokens`, `(?i)token limit exceeded`, `(?i)^4(?:00|13)\s*(?:status code)?\s*\(no body\)`, `(?i)^(?:[\w -]+ API error \(413\):|413(?:\s|:|$))`, `(?i)request[_ ](?:body|entity)[_ ](?:is[_ ])?too[_ ]large`, `(?i)exceeds the body size limit`, `(?i)payload too large`}
		for _, p := range patterns {
			overflowRegex = append(overflowRegex, regexp.MustCompile(p))
		}
		for _, p := range []string{`(?i)^(Throttling error|Service unavailable):`, `(?i)rate limit`, `(?i)too many requests`} {
			nonOverflowRegex = append(nonOverflowRegex, regexp.MustCompile(p))
		}
	})
}
func patternMatches(patterns []*regexp.Regexp, s string) bool {
	for _, p := range patterns {
		if p.MatchString(s) {
			return true
		}
	}
	return false
}
func errorMessageHasOverflow(message string) bool {
	initOverflowPatterns()
	return !patternMatches(nonOverflowRegex, message) && patternMatches(overflowRegex, message)
}
func ErrorMessageHasOverflow(message string) bool { return errorMessageHasOverflow(message) }
func IsContextOverflow(message *types.AssistantMessage, contextWindow *uint64) bool {
	initOverflowPatterns()
	if message == nil {
		return false
	}
	if message.StopReason == types.StopReasonError {
		if streamFailureStatus(message) == 413 {
			return true
		}
		if message.ErrorMessage != nil && errorMessageHasOverflow(*message.ErrorMessage) {
			return true
		}
	}
	if contextWindow != nil {
		input := message.Usage.Input + message.Usage.CacheRead
		if message.StopReason == types.StopReasonStop && input > *contextWindow {
			return true
		}
		if message.StopReason == types.StopReasonLength && message.Usage.Output == 0 && float64(input) >= float64(*contextWindow)*0.99 {
			return true
		}
	}
	return false
}
func streamFailureStatus(message *types.AssistantMessage) uint16 {
	for _, d := range message.Diagnostics {
		if d.Type != "provider_stream_failure" {
			continue
		}
		if raw, ok := d.Details.Values["status"]; ok {
			var n uint16
			if json.Unmarshal(raw, &n) == nil {
				return n
			}
		}
	}
	return 0
}
func IsContextOverflowWithWindow(message *types.AssistantMessage, contextWindow uint64) bool {
	return IsContextOverflow(message, &contextWindow)
}
