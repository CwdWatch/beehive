package core

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
)

const RequestTimingEnv = "BEEHIVE_REQUEST_TIMING"
const requestTimingMaxBytes int64 = 20 * 1024 * 1024
const requestTimingLogComponent = "coding-agent.request-timing"

func RequestTimingEnabled(settings bool) bool {
	value := strings.ToLower(os.Getenv(RequestTimingEnv))
	return settings || value == "1" || value == "true" || value == "yes"
}

func IsRequestTimingEnabled(settings bool) bool { return RequestTimingEnabled(settings) }

type RequestTimingLog struct {
	Path     string
	MaxBytes int64
}

func NewRequestTimingLog(agentDir string) RequestTimingLog {
	return RequestTimingLog{Path: filepath.Join(agentDir, "logs", "agent.jsonl"), MaxBytes: requestTimingMaxBytes}
}

func (l RequestTimingLog) Info(message string, fields map[string]any) {
	entry := make(map[string]any, len(fields)+5)
	for key, value := range fields {
		entry[key] = value
	}
	entry["ts"] = time.Now().UTC().Format(time.RFC3339Nano)
	entry["level"] = "info"
	entry["component"] = requestTimingLogComponent
	entry["msg"] = message
	entry["pid"] = os.Getpid()
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(l.Path), 0700)
	_ = l.rotateIfNeeded()
	file, err := os.OpenFile(l.Path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	_, _ = file.Write(append(line, '\n'))
	_ = file.Close()
}

func (l RequestTimingLog) rotateIfNeeded() error {
	info, err := os.Stat(l.Path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Size() <= l.MaxBytes {
		return nil
	}
	rotated := strings.TrimSuffix(l.Path, filepath.Ext(l.Path)) + ".jsonl.old"
	_ = os.Remove(rotated)
	return os.Rename(l.Path, rotated)
}

type PromptBuildTiming struct {
	messagesPtr    uintptr
	dispatchedAt   time.Time
	promptBuiltAt  time.Time
	contextEntries int
	requestSeq     uint64
}

type RequestTimingWiring struct {
	enabled        func() bool
	log            RequestTimingLog
	payloadCapture *RequestPayloadCapture
	dispatchMu     sync.Mutex
	dispatch       *time.Time
	promptBuildMu  sync.Mutex
	promptBuild    *PromptBuildTiming
	requestSeq     atomic.Uint64
}

func NewRequestTimingWiring(enabled func() bool, agentDir string) *RequestTimingWiring {
	return &RequestTimingWiring{enabled: enabled, log: NewRequestTimingLog(agentDir)}
}

func (w *RequestTimingWiring) WithPayloadCapture(agentDir string) *RequestTimingWiring {
	capture := NewRequestPayloadCapture(agentDir)
	w.payloadCapture = &capture
	return w
}

func (w *RequestTimingWiring) withPayloadCapture(capture RequestPayloadCapture) *RequestTimingWiring {
	w.payloadCapture = &capture
	return w
}

func (w *RequestTimingWiring) isEnabled() bool { return w != nil && w.enabled != nil && w.enabled() }

func (w *RequestTimingWiring) markDispatch(at time.Time) {
	w.dispatchMu.Lock()
	w.dispatch = &at
	w.dispatchMu.Unlock()
}

func (w *RequestTimingWiring) takeDispatch() (time.Time, bool) {
	w.dispatchMu.Lock()
	defer w.dispatchMu.Unlock()
	if w.dispatch == nil {
		return time.Time{}, false
	}
	at := *w.dispatch
	w.dispatch = nil
	return at, true
}

func (w *RequestTimingWiring) takePromptBuild(messagesPtr uintptr) *PromptBuildTiming {
	w.promptBuildMu.Lock()
	defer w.promptBuildMu.Unlock()
	if w.promptBuild == nil || w.promptBuild.messagesPtr != messagesPtr {
		return nil
	}
	timing := *w.promptBuild
	w.promptBuild = nil
	return &timing
}

func (w *RequestTimingWiring) setPromptBuild(timing PromptBuildTiming) {
	w.promptBuildMu.Lock()
	w.promptBuild = &timing
	w.promptBuildMu.Unlock()
}

func (w *RequestTimingWiring) nextRequestSeq() uint64 { return w.requestSeq.Add(1) }

func PassThroughTransform() agent.TransformContextFn {
	return func(_ context.Context, messages []agent.AgentMessage, _ agent.AbortSignal) ([]agent.AgentMessage, error) {
		return messages, nil
	}
}

func InstrumentTransformContext(wiring *RequestTimingWiring, transform agent.TransformContextFn) agent.TransformContextFn {
	return func(ctx context.Context, messages []agent.AgentMessage, signal agent.AbortSignal) ([]agent.AgentMessage, error) {
		if !wiring.isEnabled() {
			return transform(ctx, messages, signal)
		}
		startedAt := time.Now()
		result, err := transform(ctx, messages, signal)
		if err == nil {
			wiring.markDispatch(startedAt)
		}
		return result, err
	}
}

func InstrumentConvertToLLM(wiring *RequestTimingWiring, convert agent.ConvertToLlmFn) agent.ConvertToLlmFn {
	return func(ctx context.Context, messages []agent.AgentMessage) (agent.ProviderMessages, error) {
		if !wiring.isEnabled() {
			return convert(ctx, messages)
		}
		output, err := convert(ctx, messages)
		if err != nil {
			return output, err
		}
		dispatchedAt, ok := wiring.takeDispatch()
		if !ok {
			dispatchedAt = time.Now()
		}
		builtAt := time.Now()
		phaseMS := roundRequestTimingMS(float64(builtAt.Sub(dispatchedAt).Nanoseconds()) / 1e6)
		timing := PromptBuildTiming{
			messagesPtr: messageSliceIdentity(output.Messages), dispatchedAt: dispatchedAt,
			promptBuiltAt: builtAt, contextEntries: len(output.Messages), requestSeq: wiring.nextRequestSeq(),
		}
		wiring.setPromptBuild(timing)
		wiring.log.Info("request timing", map[string]any{
			"phase": "prompt-built", "requestSeq": timing.requestSeq, "phaseMs": phaseMS,
			"totalMs": phaseMS, "contextEntries": timing.contextEntries,
		})
		return output, nil
	}
}

func messageSliceIdentity(messages []agent.AgentMessage) uintptr {
	return reflect.ValueOf(messages).Pointer()
}

func InstrumentStreamFn(wiring *RequestTimingWiring, streamFn agent.StreamFn) agent.StreamFn {
	return func(ctx context.Context, model agent.Model, llmContext agent.LlmContext, options agent.StreamRequestOptions) (agent.ModelStream, error) {
		if !wiring.isEnabled() {
			wiring.takePromptBuild(messageSliceIdentity(llmContext.Messages))
			return streamFn(ctx, model, llmContext, options)
		}
		promptBuild := wiring.takePromptBuild(messageSliceIdentity(llmContext.Messages))
		requestSeq := wiring.nextRequestSeq()
		if promptBuild != nil {
			requestSeq = promptBuild.requestSeq
		}
		timing := NewRequestTiming(model, options, requestSeq, promptBuild, wiring.log)
		innerPayload := options.OnPayload
		capture := wiring.payloadCapture
		sessionID := options.SessionID
		options.OnPayload = func(payload any, payloadModel agent.Model) (any, bool) {
			next := payload
			if innerPayload != nil {
				if replacement, replace := innerPayload(payload, payloadModel); replace {
					next = replacement
				}
			}
			timing.RecordRequestBytes(measureRequestBytes(next))
			timing.MarkRequestSent()
			if capture != nil {
				capture.Record(next, payloadModel, sessionID, requestSeq)
			}
			return next, true
		}
		innerResponse := options.OnResponse
		options.OnResponse = func(response agent.ProviderResponse, responseModel agent.Model) {
			timing.MarkFirstByte()
			if innerResponse != nil {
				innerResponse(response, responseModel)
			}
		}
		stream, err := streamFn(ctx, model, llmContext, options)
		if err != nil {
			if ctx.Err() != nil {
				timing.EmitSummary(RequestTimingAborted)
			} else {
				timing.EmitSummary(RequestTimingFailed)
			}
			return nil, err
		}
		if ctx.Err() != nil {
			if stream != nil {
				stream.Close()
			}
			timing.EmitSummary(RequestTimingAborted)
			return nil, ctx.Err()
		}
		return &requestTimingStream{inner: stream, timing: timing}, nil
	}
}

type requestTimingStream struct {
	inner  agent.ModelStream
	timing *RequestTiming
}

func (s *requestTimingStream) NextEvent(ctx context.Context) (*agent.AssistantMessageEvent, error) {
	event, err := s.inner.NextEvent(ctx)
	if err != nil {
		if ctx.Err() != nil {
			s.timing.EmitSummary(RequestTimingAborted)
		} else {
			s.timing.EmitSummary(RequestTimingFailed)
		}
		return nil, err
	}
	if event == nil {
		s.timing.EmitSummary(RequestTimingAborted)
		return nil, nil
	}
	if isRequestTimingFirstTokenEvent(event) {
		s.timing.MarkFirstToken()
	}
	switch event.Kind {
	case "start":
		s.timing.MarkFirstByte()
	case "done":
		if event.Message != nil {
			s.timing.MarkStreamDone(requestTimingStopReason(event.Reason), event.Message.ErrorMessage)
			s.timing.MarkUsage(&event.Message.Usage)
		}
		s.timing.EmitSummary(RequestTimingDone)
	case "error":
		if event.Error != nil {
			s.timing.MarkStreamDone(requestTimingStopReason(event.Reason), event.Error.ErrorMessage)
			s.timing.MarkUsage(&event.Error.Usage)
		}
		if event.Reason == agent.StopReasonAborted {
			s.timing.EmitSummary(RequestTimingAborted)
		} else {
			s.timing.EmitSummary(RequestTimingFailed)
		}
	}
	return event, nil
}

func (s *requestTimingStream) Result() (agent.AssistantMessage, error) { return s.inner.Result() }
func (s *requestTimingStream) Close() {
	s.timing.EmitSummary(RequestTimingAborted)
	s.inner.Close()
}

func isRequestTimingFirstTokenEvent(event *agent.AssistantMessageEvent) bool {
	switch event.Kind {
	case "textStart", "textDelta", "thinkingStart", "thinkingDelta", "toolCallStart", "toolCallDelta":
		return true
	default:
		return false
	}
}

func requestTimingStopReason(reason agent.StopReason) string {
	switch reason {
	case agent.StopReasonStop:
		return "stop"
	case agent.StopReasonLength:
		return "length"
	case agent.StopReasonToolUse:
		return "toolUse"
	case agent.StopReasonError:
		return "error"
	case agent.StopReasonAborted:
		return "aborted"
	default:
		return string(reason)
	}
}

func measureRequestBytes(payload any) *uint64 {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	bytes := uint64(len(encoded))
	return &bytes
}

func elapsedRequestTimingMS(from, to time.Time) float64 {
	return float64(to.Sub(from).Nanoseconds()) / 1e6
}

func roundRequestTimingMS(deltaMS float64) float64 { return math.Round(deltaMS*10) / 10 }
