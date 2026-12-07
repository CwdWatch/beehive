package daemon

import (
	"bytes"
	"encoding/json"
	"sync"
)

type AcpFrameSink chan map[string]any
type AcpUpdateProducer struct {
	sessionID                                           string
	sink                                                AcpFrameSink
	mu                                                  sync.Mutex
	eventSequence, nextPromptTurnID, activePromptTurnID uint64
	admission                                           acpAdmission
}
type acpAdmissionMode uint8

const (
	acpBuffering acpAdmissionMode = iota
	acpOpen
	acpClosed
)

type acpAdmission struct {
	mode acpAdmissionMode
	held []map[string]any
}

func NewAcpUpdateProducer(sessionID string, sink AcpFrameSink) *AcpUpdateProducer {
	return &AcpUpdateProducer{sessionID: sessionID, sink: sink, admission: acpAdmission{mode: acpBuffering}}
}
func (p *AcpUpdateProducer) BeginPrompt() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextPromptTurnID++
	p.activePromptTurnID = p.nextPromptTurnID
	return p.activePromptTurnID
}
func (p *AcpUpdateProducer) ActivePromptTurn() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.activePromptTurnID
}
func (p *AcpUpdateProducer) FinishPrompt(turnID uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.activePromptTurnID == turnID {
		p.activePromptTurnID = 0
	}
}
func (p *AcpUpdateProducer) CommitSessionNewResponse() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.admission.mode != acpBuffering {
		return
	}
	p.admission.mode = acpOpen
	for _, frame := range p.admission.held {
		p.send(frame)
	}
	p.admission.held = nil
}
func (p *AcpUpdateProducer) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.admission.mode = acpClosed
	p.admission.held = nil
}
func (p *AcpUpdateProducer) Publish(update map[string]any, turnID uint64, phase BeehiveEventPhase, outcome *BeehiveOutcome) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.eventSequence++
	frame := p.correlate(update, turnID, phase, outcome, p.eventSequence)
	switch p.admission.mode {
	case acpBuffering:
		p.admission.held = append(p.admission.held, frame)
		return true
	case acpOpen:
		return p.send(frame)
	case acpClosed:
		return false
	}
	return false
}
func (p *AcpUpdateProducer) correlate(update map[string]any, turn uint64, phase BeehiveEventPhase, outcome *BeehiveOutcome, sequence uint64) map[string]any {
	value := make(map[string]any, len(update))
	for k, v := range update {
		value[k] = v
	}
	inputMeta, _ := value["_meta"].(map[string]any)
	meta := make(map[string]any, len(inputMeta))
	for k, v := range inputMeta {
		meta[k] = v
	}
	value["_meta"] = meta
	inputPayload, _ := meta[BeehiveMetaNamespace].(map[string]any)
	payload := make(map[string]any, len(inputPayload))
	for k, v := range inputPayload {
		payload[k] = v
	}
	meta[BeehiveMetaNamespace] = payload
	payload["promptTurnId"] = turn
	payload["eventSequence"] = sequence
	payload["phase"] = phase
	if outcome == nil {
		delete(payload, "outcome")
	} else {
		payload["outcome"] = *outcome
	}
	// Round-trip through JSON-compatible values to detach nested maps supplied by the caller.
	raw, _ := json.Marshal(value)
	var detached map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	_ = decoder.Decode(&detached)
	return map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": p.sessionID, "update": detached}}
}
func (p *AcpUpdateProducer) send(frame map[string]any) (sent bool) {
	if p.sink == nil {
		return false
	}
	defer func() { _ = recover() }()
	p.sink <- frame
	return true
}
