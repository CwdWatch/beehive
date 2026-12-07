package ai

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

const (
	fauxAPI            = "faux"
	fauxProviderName   = "faux"
	fauxModelID        = "faux-1"
	fauxModelName      = "Faux Model"
	fauxQueueExhausted = "No more faux responses queued"
)

type FauxModelDefinition struct {
	ID            string
	Name          *string
	Reasoning     *bool
	Input         []types.ModelInput
	Cost          *types.ModelCost
	ContextWindow *uint64
	MaxTokens     *uint64
}

type FauxAssistantMessageOptions struct {
	StopReason   *types.StopReason
	ErrorMessage *string
	ResponseID   *string
	Timestamp    *uint64
}

func FauxText(text string) types.AssistantContentBlock {
	return types.AssistantContentBlock{Type: "text", Text: &types.TextContent{Text: text}}
}
func FauxThinking(text string) types.AssistantContentBlock {
	return types.AssistantContentBlock{Type: "thinking", Thinking: &types.ThinkingContent{Thinking: text}}
}
func FauxToolCall(name string, args map[string]json.RawMessage, id *string) types.AssistantContentBlock {
	callID := RandomFauxID("tool")
	if id != nil {
		callID = *id
	}
	arguments := types.NewOrderedObject()
	keys := make([]string, 0, len(args))
	for key := range args {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		arguments.Set(key, args[key])
	}
	return types.AssistantContentBlock{Type: "toolCall", ToolCall: &types.ToolCall{ID: callID, Name: name, Arguments: arguments}}
}
func RandomFauxID(prefix string) string {
	return fmt.Sprintf("%s:%d:%x", prefix, time.Now().UnixMilli(), rand.Uint32())
}
func FauxAssistantTextMessage(text string, opts FauxAssistantMessageOptions) types.AssistantMessage {
	return FauxAssistantMessage([]types.AssistantContentBlock{FauxText(text)}, opts)
}
func FauxAssistantMessage(content []types.AssistantContentBlock, opts FauxAssistantMessageOptions) types.AssistantMessage {
	stop := types.StopReasonStop
	if opts.StopReason != nil {
		stop = *opts.StopReason
	}
	stamp := uint64(time.Now().UnixMilli())
	if opts.Timestamp != nil {
		stamp = *opts.Timestamp
	}
	return types.AssistantMessage{Content: content, Api: fauxAPI, Provider: fauxProviderName, Model: fauxModelID, ResponseID: opts.ResponseID, Diagnostics: []types.AssistantMessageDiagnostic{}, Usage: types.Usage{}, StopReason: stop, ErrorMessage: opts.ErrorMessage, Timestamp: stamp, Rest: types.NewOrderedObject()}
}

type FauxResponseFactory func(context Context, options *StreamOptions, callCount uint64, model Model) (types.AssistantMessage, error)
type FauxResponseStep struct {
	Message *types.AssistantMessage
	DelayMS uint64
	Factory FauxResponseFactory
}
type FauxProviderRegistration struct {
	API      string
	Models   []Model
	sourceID string
	state    *fauxState
}
type fauxState struct {
	mu          sync.Mutex
	count       uint64
	keys        []*string
	pending     []FauxResponseStep
	last        *FauxResponseStep
	repeat      bool
	promptCache map[string]string
}

func (r *FauxProviderRegistration) next() *FauxResponseStep {
	r.state.mu.Lock()
	defer r.state.mu.Unlock()
	if len(r.state.pending) > 0 {
		v := r.state.pending[0]
		r.state.pending = r.state.pending[1:]
		r.state.last = &v
		return &v
	}
	if r.state.repeat && r.state.last != nil {
		v := *r.state.last
		return &v
	}
	return nil
}
func (r *FauxProviderRegistration) GetModel() Model { return r.Models[0] }
func (r *FauxProviderRegistration) GetModelByID(id string) *Model {
	for i := range r.Models {
		if r.Models[i].ID == id {
			m := r.Models[i]
			return &m
		}
	}
	return nil
}
func (r *FauxProviderRegistration) CallCount() uint64 {
	r.state.mu.Lock()
	defer r.state.mu.Unlock()
	return r.state.count
}
func (r *FauxProviderRegistration) ReceivedAPIKeys() []*string {
	r.state.mu.Lock()
	defer r.state.mu.Unlock()
	return append([]*string(nil), r.state.keys...)
}
func (r *FauxProviderRegistration) SetResponses(xs []FauxResponseStep) {
	r.state.mu.Lock()
	defer r.state.mu.Unlock()
	r.state.pending = append([]FauxResponseStep(nil), xs...)
}
func (r *FauxProviderRegistration) AppendResponses(xs []FauxResponseStep) {
	r.state.mu.Lock()
	defer r.state.mu.Unlock()
	r.state.pending = append(r.state.pending, xs...)
}
func (r *FauxProviderRegistration) GetPendingResponseCount() int {
	r.state.mu.Lock()
	defer r.state.mu.Unlock()
	return len(r.state.pending)
}
func (r *FauxProviderRegistration) SetRepeatLastResponse(v bool) {
	r.state.mu.Lock()
	defer r.state.mu.Unlock()
	r.state.repeat = v
}
func (r *FauxProviderRegistration) Unregister() { UnregisterAPIProviders(r.sourceID) }

type RegisterFauxProviderOptions struct {
	API, Provider              *string
	Models                     []FauxModelDefinition
	TokensPerSecond            *float64
	TokenSizeMin, TokenSizeMax *int
}
type fauxProvider struct {
	api, provider string
	state         *fauxState
	min, max      int
	rate          *float64
}

func (p *fauxProvider) API() string { return p.api }
func (p *fauxProvider) StreamSimple(model Model, ctx Context, opts *SimpleStreamOptions) *AssistantMessageEventStream {
	if opts == nil {
		return p.Stream(model, ctx, nil)
	}
	return p.Stream(model, ctx, &opts.Base)
}
func (p *fauxProvider) Stream(model Model, ctx Context, opts *StreamOptions) *AssistantMessageEventStream {
	w, r := NewAssistantMessageEventStream()
	step := p.stateNext()
	p.state.mu.Lock()
	p.state.count++
	var key *string
	if opts != nil && opts.APIKey != nil {
		copied := *opts.APIKey
		key = &copied
	}
	p.state.keys = append(p.state.keys, key)
	p.state.mu.Unlock()
	go func() {
		if opts != nil && opts.OnResponse != nil {
			opts.OnResponse(types.ProviderResponse{Status: 200, Headers: map[string]string{}}, &model)
		}
		if step == nil {
			msg := newFauxError(fauxQueueExhausted, p.api, p.provider, model.ID)
			msg = estimateFauxUsage(msg, ctx, opts, p.state)
			pushFauxEvent(w, "error", map[string]any{"reason": "error", "error": msg})
			w.End(&msg)
			return
		}
		if step.DelayMS > 0 {
			timer := time.NewTimer(time.Duration(step.DelayMS) * time.Millisecond)
			defer timer.Stop()
			if opts != nil && opts.Signal != nil {
				select {
				case <-timer.C:
				case <-opts.Signal.Done():
					partial := types.AssistantMessage{}
					if step.Message != nil {
						partial = *step.Message
						partial.Content = []types.AssistantContentBlock{}
					}
					fauxAbort(w, partial)
					return
				}
			} else {
				<-timer.C
			}
		}
		var msg types.AssistantMessage
		var err error
		if step.Factory != nil {
			p.state.mu.Lock()
			count := p.state.count
			p.state.mu.Unlock()
			msg, err = step.Factory(ctx, opts, count, model)
		} else if step.Message != nil {
			msg = *step.Message
		} else {
			err = fmt.Errorf("empty faux response step")
		}
		if err != nil {
			msg = newFauxError(err.Error(), p.api, p.provider, model.ID)
			pushFauxEvent(w, "error", map[string]any{"reason": "error", "error": msg})
			w.End(&msg)
			return
		}
		msg.Api = p.api
		msg.Provider = p.provider
		msg.Model = model.ID
		msg.Timestamp = uint64(time.Now().UnixMilli())
		msg = estimateFauxUsage(msg, ctx, opts, p.state)
		streamFauxDeltas(w, msg, p.min, p.max, p.rate, opts)
	}()
	return r
}
func (p *fauxProvider) stateNext() *FauxResponseStep {
	r := &FauxProviderRegistration{state: p.state}
	return r.next()
}
func RegisterFauxProvider(opts RegisterFauxProviderOptions) *FauxProviderRegistration {
	api := RandomFauxID(fauxAPI)
	if opts.API != nil {
		api = *opts.API
	}
	provider := fauxProviderName
	if opts.Provider != nil {
		provider = *opts.Provider
	}
	id := RandomFauxID("faux-provider")
	max := 5
	if opts.TokenSizeMax != nil {
		max = *opts.TokenSizeMax
	}
	min := 3
	if opts.TokenSizeMin != nil {
		min = *opts.TokenSizeMin
	}
	if min < 1 {
		min = 1
	}
	if min > max {
		min = max
	}
	if max < 1 {
		max = 1
	}
	state := &fauxState{promptCache: map[string]string{}}
	defs := opts.Models
	if defs == nil {
		defs = []FauxModelDefinition{{ID: fauxModelID, Name: fauxStringPtr(fauxModelName), Reasoning: fauxBoolPtr(false), Input: []types.ModelInput{types.ModelInputText, types.ModelInputImage}, ContextWindow: fauxU64Ptr(128000), MaxTokens: fauxU64Ptr(16384)}}
	}
	models := make([]Model, 0, len(defs))
	for _, d := range defs {
		name := d.ID
		if d.Name != nil {
			name = *d.Name
		}
		reasoning := false
		if d.Reasoning != nil {
			reasoning = *d.Reasoning
		}
		input := d.Input
		if input == nil {
			input = []types.ModelInput{types.ModelInputText, types.ModelInputImage}
		}
		cost := types.ModelCost{}
		if d.Cost != nil {
			cost = *d.Cost
		}
		cw := uint64(128000)
		if d.ContextWindow != nil {
			cw = *d.ContextWindow
		}
		mt := uint64(16384)
		if d.MaxTokens != nil {
			mt = *d.MaxTokens
		}
		models = append(models, Model{ID: d.ID, Name: name, Api: api, Provider: provider, BaseURL: "http://localhost:0", Reasoning: reasoning, Input: input, Cost: cost, ContextWindow: cw, MaxTokens: mt})
	}
	RegisterAPIProvider(&fauxProvider{api: api, provider: provider, state: state, min: min, max: max, rate: opts.TokensPerSecond}, id)
	return &FauxProviderRegistration{API: api, Models: models, sourceID: id, state: state}
}
func fauxStringPtr(s string) *string { return &s }
func fauxBoolPtr(v bool) *bool       { return &v }
func fauxU64Ptr(v uint64) *uint64    { return &v }
func FauxAssistantMessageStep(m types.AssistantMessage) FauxResponseStep {
	return FauxResponseStep{Message: &m}
}
func FauxDelayedMessageStep(m types.AssistantMessage, delay uint64) FauxResponseStep {
	return FauxResponseStep{Message: &m, DelayMS: delay}
}

func newFauxError(text, api, provider, model string) types.AssistantMessage {
	return types.AssistantMessage{Content: []types.AssistantContentBlock{}, Api: api, Provider: provider, Model: model, Diagnostics: []types.AssistantMessageDiagnostic{}, Usage: types.Usage{}, StopReason: types.StopReasonError, ErrorMessage: &text, Timestamp: uint64(time.Now().UnixMilli()), Rest: types.NewOrderedObject()}
}
func estimateFauxTokens(s string) uint64 {
	n := len([]rune(s))
	return uint64(math.Ceil(float64(n) / 4))
}
func fauxBlockText(b types.AssistantContentBlock) string {
	switch b.Type {
	case "text":
		if b.Text != nil {
			return b.Text.Text
		}
	case "thinking":
		if b.Thinking != nil {
			return b.Thinking.Thinking
		}
	case "toolCall":
		if b.ToolCall != nil {
			v, _ := json.Marshal(b.ToolCall.Arguments)
			return b.ToolCall.Name + ":" + string(v)
		}
	}
	return ""
}
func estimateFauxUsage(m types.AssistantMessage, ctx Context, opts *StreamOptions, state *fauxState) types.AssistantMessage {
	parts := make([]string, 0, len(ctx.Messages)+2)
	if ctx.SystemPrompt != nil {
		parts = append(parts, "system:"+*ctx.SystemPrompt)
	}
	for _, msg := range ctx.Messages {
		var content string
		if msg.User != nil {
			if msg.User.Content.Blocks == nil {
				content = msg.User.Content.Text
			} else {
				blocks := make([]string, 0, len(msg.User.Content.Blocks))
				for _, b := range msg.User.Content.Blocks {
					blocks = append(blocks, fauxMessageUserBlockText(b))
				}
				content = strings.Join(blocks, "\n")
			}
		} else if msg.Assistant != nil {
			blocks := make([]string, 0, len(msg.Assistant.Content))
			for _, b := range msg.Assistant.Content {
				blocks = append(blocks, fauxBlockText(b))
			}
			content = strings.Join(blocks, "\n")
		} else if msg.ToolResult != nil {
			blocks := []string{msg.ToolResult.ToolName}
			for _, b := range msg.ToolResult.Content {
				blocks = append(blocks, fauxUserBlockText(b))
			}
			content = strings.Join(blocks, "\n")
		}
		parts = append(parts, msg.Role+":"+content)
	}
	if len(ctx.Tools) > 0 {
		x, _ := json.Marshal(ctx.Tools)
		parts = append(parts, "tools:"+string(x))
	}
	promptText := strings.Join(parts, "\n\n")
	in := estimateFauxTokens(promptText)
	outText := make([]string, 0, len(m.Content))
	for _, b := range m.Content {
		outText = append(outText, fauxBlockText(b))
	}
	out := estimateFauxTokens(strings.Join(outText, "\n"))
	var cr, cw uint64
	if opts != nil && opts.SessionID != nil {
		state.mu.Lock()
		if opts.CacheRetention == nil || *opts.CacheRetention != "none" {
			prev, ok := state.promptCache[*opts.SessionID]
			if ok {
				common := 0
				aa, bb := []rune(prev), []rune(promptText)
				for common < len(aa) && common < len(bb) && aa[common] == bb[common] {
					common++
				}
				cr = estimateFauxTokens(string(aa[:common]))
				cw = estimateFauxTokens(string(bb[common:]))
				if cr > in {
					cr = in
				}
				in -= cr
			} else {
				cw = in
			}
			state.promptCache[*opts.SessionID] = promptText
		}
		state.mu.Unlock()
	}
	m.Usage = types.Usage{Input: in, Output: out, CacheRead: cr, CacheWrite: cw, TotalTokens: in + out + cr + cw}
	return m
}
func fauxMessageUserBlockText(b types.UserContentBlock) string {
	payload := UserBlockPayloadFor(b)
	switch payload.Kind {
	case "text":
		return payload.Text
	case "image", "video":
		return fmt.Sprintf("[%s:%s:%d]", payload.Kind, payload.MimeType, len(payload.Data))
	default:
		return payload.Opaque
	}
}

func fauxUserBlockText(b types.UserContentBlock) string {
	return fauxMessageUserBlockText(b)
}
func pushFauxEvent(w *AssistantMessageEventWriter, typ string, fields map[string]any) {
	fields["type"] = typ
	raw, _ := json.Marshal(fields)
	w.Push(types.AssistantMessageEvent{Type: typ, Raw: raw})
}
func fauxPartial(m types.AssistantMessage) types.AssistantMessage {
	m.Content = []types.AssistantContentBlock{}
	return m
}
func streamFauxDeltas(w *AssistantMessageEventWriter, m types.AssistantMessage, min, max int, rate *float64, opts *StreamOptions) {
	partial := fauxPartial(m)
	if opts != nil && opts.Signal != nil && opts.Signal.Err() != nil {
		aborted := newFauxError("Request was aborted", m.Api, m.Provider, m.Model)
		aborted.StopReason = types.StopReasonAborted
		pushFauxEvent(w, "error", map[string]any{"reason": "aborted", "error": aborted})
		w.End(&aborted)
		return
	}
	pushFauxEvent(w, "start", map[string]any{"partial": partial})
	for i, b := range m.Content {
		if opts != nil && opts.Signal != nil && opts.Signal.Err() != nil {
			fauxAbort(w, partial)
			return
		}
		partial.Content = append(partial.Content, emptyFauxBlock(b))
		switch b.Type {
		case "text":
			pushFauxEvent(w, "text_start", map[string]any{"contentIndex": i, "partial": partial})
			if b.Text != nil {
				for _, chunk := range fauxChunks(b.Text.Text, min, max) {
					if !fauxDelay(chunk, rate, opts) {
						fauxAbort(w, partial)
						return
					}
					partial.Content[i].Text.Text += chunk
					pushFauxEvent(w, "text_delta", map[string]any{"contentIndex": i, "delta": chunk, "partial": partial})
				}
				pushFauxEvent(w, "text_end", map[string]any{"contentIndex": i, "content": b.Text.Text, "partial": partial})
			}
		case "thinking":
			pushFauxEvent(w, "thinking_start", map[string]any{"contentIndex": i, "partial": partial})
			if b.Thinking != nil {
				for _, chunk := range fauxChunks(b.Thinking.Thinking, min, max) {
					if !fauxDelay(chunk, rate, opts) {
						fauxAbort(w, partial)
						return
					}
					partial.Content[i].Thinking.Thinking += chunk
					pushFauxEvent(w, "thinking_delta", map[string]any{"contentIndex": i, "delta": chunk, "partial": partial})
				}
				pushFauxEvent(w, "thinking_end", map[string]any{"contentIndex": i, "content": b.Thinking.Thinking, "partial": partial})
			}
		case "toolCall":
			pushFauxEvent(w, "toolcall_start", map[string]any{"contentIndex": i, "partial": partial})
			if b.ToolCall != nil {
				raw, _ := json.Marshal(b.ToolCall.Arguments)
				for _, chunk := range fauxChunks(string(raw), min, max) {
					if !fauxDelay(chunk, rate, opts) {
						fauxAbort(w, partial)
						return
					}
					pushFauxEvent(w, "toolcall_delta", map[string]any{"contentIndex": i, "delta": chunk, "partial": partial})
				}
				partial.Content[i] = b
				pushFauxEvent(w, "toolcall_end", map[string]any{"contentIndex": i, "toolCall": b.ToolCall, "partial": partial})
			}
		}
	}
	if m.StopReason == types.StopReasonError || m.StopReason == types.StopReasonAborted {
		pushFauxEvent(w, "error", map[string]any{"reason": string(m.StopReason), "error": m})
		w.End(&m)
		return
	}
	pushFauxEvent(w, "done", map[string]any{"reason": string(m.StopReason), "message": m})
	w.End(&m)
}
func emptyFauxBlock(b types.AssistantContentBlock) types.AssistantContentBlock {
	switch b.Type {
	case "text":
		return types.AssistantContentBlock{Type: "text", Text: &types.TextContent{}}
	case "thinking":
		return types.AssistantContentBlock{Type: "thinking", Thinking: &types.ThinkingContent{}}
	case "toolCall":
		if b.ToolCall != nil {
			return types.AssistantContentBlock{Type: "toolCall", ToolCall: &types.ToolCall{ID: b.ToolCall.ID, Name: b.ToolCall.Name, Arguments: types.OrderedObject{Values: map[string]json.RawMessage{}}}}
		}
	}
	return b
}
func fauxChunks(s string, min, max int) []string {
	rr := []rune(s)
	if len(rr) == 0 {
		return []string{""}
	}
	var out []string
	for i := 0; i < len(rr); {
		size := min + rand.Intn(max-min+1)
		end := i + size*4
		if end > len(rr) {
			end = len(rr)
		}
		out = append(out, string(rr[i:end]))
		i = end
	}
	return out
}
func fauxDelay(chunk string, rate *float64, opts *StreamOptions) bool {
	if rate != nil && *rate > 0 {
		d := time.Duration(float64(estimateFauxTokens(chunk)) / *rate * float64(time.Second))
		t := time.NewTimer(d)
		defer t.Stop()
		if opts != nil && opts.Signal != nil {
			select {
			case <-t.C:
			case <-opts.Signal.Done():
				return false
			}
		} else {
			<-t.C
		}
	}
	return opts == nil || opts.Signal == nil || opts.Signal.Err() == nil
}
func fauxAbort(w *AssistantMessageEventWriter, m types.AssistantMessage) {
	m.StopReason = types.StopReasonAborted
	err := "Request was aborted"
	m.ErrorMessage = &err
	m.Timestamp = uint64(time.Now().UnixMilli())
	pushFauxEvent(w, "error", map[string]any{"reason": "aborted", "error": m})
	w.End(&m)
}
