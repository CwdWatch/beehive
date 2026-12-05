package core

import (
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
)

type requestTimingOutcome string

const (
	requestTimingDone    requestTimingOutcome = "done"
	requestTimingAborted requestTimingOutcome = "aborted"
	requestTimingFailed  requestTimingOutcome = "failed"
)

type requestInfo struct {
	model     string
	provider  string
	api       string
	sessionID *string
}

func (i requestInfo) fields() map[string]any {
	fields := map[string]any{"model": i.model}
	if i.provider != "" {
		fields["provider"] = i.provider
	}
	if i.api != "" {
		fields["api"] = i.api
	}
	if i.sessionID != nil {
		fields["sessionId"] = *i.sessionID
	}
	return fields
}

type timingUsage struct {
	input, output, cacheRead, cacheWrite uint64
}

func newTimingUsage(usage *agent.Usage) *timingUsage {
	if usage == nil {
		return nil
	}
	return &timingUsage{input: usage.Input, output: usage.Output, cacheRead: usage.CacheRead, cacheWrite: usage.CacheWrite}
}

func (u timingUsage) fields() map[string]any {
	return map[string]any{"input": u.input, "output": u.output, "cacheRead": u.cacheRead, "cacheWrite": u.cacheWrite}
}

type requestTiming struct {
	requestSeq        uint64
	info              requestInfo
	log               RequestTimingLog
	dispatchedAt      *time.Time
	promptBuiltAt     *time.Time
	contextEntries    *int
	streamFnEnteredAt time.Time
	mu                sync.Mutex
	requestSentAt     *time.Time
	requestBytes      *uint64
	firstByteAt       *time.Time
	firstTokenAt      *time.Time
	streamDoneAt      *time.Time
	stopReason        *string
	errorMessage      *string
	usage             *timingUsage
	summaryEmitted    bool
}

func newRequestTiming(model agent.Model, options agent.StreamRequestOptions, requestSeq uint64, promptBuild *PromptBuildTiming, log RequestTimingLog) *requestTiming {
	timing := &requestTiming{
		requestSeq:        requestSeq,
		info:              requestInfo{model: model.ID, provider: model.Provider, api: model.API, sessionID: options.SessionID},
		log:               log,
		streamFnEnteredAt: time.Now(),
	}
	if promptBuild != nil {
		dispatchedAt := promptBuild.dispatchedAt
		promptBuiltAt := promptBuild.promptBuiltAt
		contextEntries := promptBuild.contextEntries
		timing.dispatchedAt = &dispatchedAt
		timing.promptBuiltAt = &promptBuiltAt
		timing.contextEntries = &contextEntries
	}
	return timing
}

func (t *requestTiming) markRequestSent() {
	now := time.Now()
	t.mu.Lock()
	if t.requestSentAt != nil {
		t.mu.Unlock()
		return
	}
	t.requestSentAt = &now
	from := t.streamFnEnteredAt
	if t.promptBuiltAt != nil {
		from = *t.promptBuiltAt
	}
	phaseMS := roundRequestTimingMS(elapsedRequestTimingMS(from, now))
	totalMS := t.totalFromDispatch(now)
	contextEntries := t.contextEntries
	t.mu.Unlock()
	fields := map[string]any{"phase": "request-sent", "phaseMs": phaseMS}
	if totalMS != nil {
		fields["totalMs"] = *totalMS
	}
	if contextEntries != nil {
		fields["contextEntries"] = *contextEntries
	}
	t.emit("request timing", fields)
}

func (t *requestTiming) recordRequestBytes(requestBytes *uint64) {
	t.mu.Lock()
	if requestBytes == nil {
		t.requestBytes = nil
	} else {
		bytes := *requestBytes
		t.requestBytes = &bytes
	}
	t.mu.Unlock()
}

func (t *requestTiming) markFirstByte() {
	now := time.Now()
	t.mu.Lock()
	if t.firstByteAt != nil {
		t.mu.Unlock()
		return
	}
	t.firstByteAt = &now
	from := t.streamFnEnteredAt
	var phaseFrom *string
	if t.requestSentAt != nil {
		from = *t.requestSentAt
	} else {
		if t.promptBuiltAt != nil {
			from = *t.promptBuiltAt
		}
		value := "prompt-built"
		phaseFrom = &value
	}
	phaseMS := roundRequestTimingMS(elapsedRequestTimingMS(from, now))
	totalMS := t.totalFromDispatch(now)
	requestBytes := t.requestBytes
	t.mu.Unlock()
	fields := map[string]any{"phase": "first-byte", "phaseMs": phaseMS}
	if phaseFrom != nil {
		fields["phaseFrom"] = *phaseFrom
	}
	if totalMS != nil {
		fields["totalMs"] = *totalMS
	}
	if requestBytes != nil {
		fields["requestBytes"] = *requestBytes
	}
	t.emit("request timing", fields)
}

func (t *requestTiming) markFirstToken() {
	now := time.Now()
	t.mu.Lock()
	if t.firstTokenAt != nil {
		t.mu.Unlock()
		return
	}
	t.firstTokenAt = &now
	from := t.streamFnEnteredAt
	if t.firstByteAt != nil {
		from = *t.firstByteAt
	} else if t.requestSentAt != nil {
		from = *t.requestSentAt
	}
	phaseMS := roundRequestTimingMS(elapsedRequestTimingMS(from, now))
	totalMS := t.totalFromDispatch(now)
	t.mu.Unlock()
	fields := map[string]any{"phase": "first-token", "phaseMs": phaseMS}
	if totalMS != nil {
		fields["totalMs"] = *totalMS
	}
	t.emit("request timing", fields)
}

func (t *requestTiming) markStreamDone(stopReason string, errorMessage *string) {
	now := time.Now()
	t.mu.Lock()
	t.stopReason = &stopReason
	if errorMessage == nil {
		t.errorMessage = nil
	} else {
		message := *errorMessage
		t.errorMessage = &message
	}
	t.streamDoneAt = &now
	t.mu.Unlock()
}

func (t *requestTiming) markUsage(usage *agent.Usage) {
	t.mu.Lock()
	t.usage = newTimingUsage(usage)
	t.mu.Unlock()
}

func (t *requestTiming) emitSummary(outcome requestTimingOutcome) {
	t.mu.Lock()
	if t.summaryEmitted {
		t.mu.Unlock()
		return
	}
	t.summaryEmitted = true
	doneAt := time.Now()
	if t.streamDoneAt != nil {
		doneAt = *t.streamDoneAt
	}
	phases := map[string]any{}
	if t.dispatchedAt != nil && t.promptBuiltAt != nil {
		phases["dispatchToPromptBuiltMs"] = roundRequestTimingMS(elapsedRequestTimingMS(*t.dispatchedAt, *t.promptBuiltAt))
	}
	requestStart := t.streamFnEnteredAt
	if t.promptBuiltAt != nil {
		requestStart = *t.promptBuiltAt
	}
	if t.requestSentAt != nil {
		phases["promptBuiltToRequestSentMs"] = roundRequestTimingMS(elapsedRequestTimingMS(requestStart, *t.requestSentAt))
	}
	if t.requestSentAt != nil && t.firstByteAt != nil {
		phases["requestSentToFirstByteMs"] = roundRequestTimingMS(elapsedRequestTimingMS(*t.requestSentAt, *t.firstByteAt))
	}
	firstTokenFrom := t.firstByteAt
	if firstTokenFrom == nil {
		firstTokenFrom = t.requestSentAt
	}
	if t.firstTokenAt != nil && firstTokenFrom != nil {
		phases["firstByteToFirstTokenMs"] = roundRequestTimingMS(elapsedRequestTimingMS(*firstTokenFrom, *t.firstTokenAt))
	}
	if t.firstTokenAt != nil {
		phases["firstTokenToStreamDoneMs"] = roundRequestTimingMS(elapsedRequestTimingMS(*t.firstTokenAt, doneAt))
	}
	fields := map[string]any{"phase": "stream-done", "requestSeq": t.requestSeq, "outcome": string(outcome), "phases": phases}
	for key, value := range t.info.fields() {
		fields[key] = value
	}
	if t.contextEntries != nil {
		fields["contextEntries"] = *t.contextEntries
	}
	if t.requestBytes != nil {
		fields["requestBytes"] = *t.requestBytes
	}
	totalMS := t.totalFromDispatch(doneAt)
	if totalMS == nil {
		value := roundRequestTimingMS(elapsedRequestTimingMS(t.streamFnEnteredAt, doneAt))
		totalMS = &value
	}
	fields["totalMs"] = *totalMS
	if t.stopReason != nil {
		fields["stopReason"] = *t.stopReason
	}
	if t.errorMessage != nil {
		fields["errorMessage"] = *t.errorMessage
	}
	if t.usage != nil {
		fields["usage"] = t.usage.fields()
	}
	t.mu.Unlock()
	t.log.Info("request timing summary", fields)
}

func (t *requestTiming) emit(message string, fields map[string]any) {
	fields["requestSeq"] = t.requestSeq
	for key, value := range t.info.fields() {
		fields[key] = value
	}
	t.log.Info(message, fields)
}

func (t *requestTiming) totalFromDispatch(at time.Time) *float64 {
	if t.dispatchedAt == nil {
		return nil
	}
	total := roundRequestTimingMS(elapsedRequestTimingMS(*t.dispatchedAt, at))
	return &total
}
