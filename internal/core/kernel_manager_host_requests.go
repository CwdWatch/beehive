package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

func (i *Inner) startHostRequest(requestID string, data json.RawMessage, generation uint64) {
	i.guardedMu.Lock()
	if i.guarded.lifecycle.generation() != generation {
		i.guardedMu.Unlock()
		return
	}
	if _, ok := i.handledHostRequestIDs[requestID]; ok {
		i.guardedMu.Unlock()
		return
	}
	i.handledHostRequestIDs[requestID] = struct{}{}
	i.handledHostRequestOrder = append(i.handledHostRequestOrder, requestID)
	for len(i.handledHostRequestIDs) > MAX_HANDLED_HOST_REQUEST_IDS {
		oldest := i.handledHostRequestOrder[0]
		i.handledHostRequestOrder = i.handledHostRequestOrder[1:]
		delete(i.handledHostRequestIDs, oldest)
	}
	i.hostRequests.Add(1)
	writeReply := i.writeProtocolFrame
	i.guardedMu.Unlock()
	go func() {
		defer i.hostRequests.Done()
		result, err := i.handleHostRequest(data)
		var reply any
		if err != nil {
			i.appendDiagnostic(fmt.Sprintf("host request failed for %s: %v", requestID, err))
			reply = struct {
				Status string `json:"status"`
				Error  string `json:"error"`
			}{"error", err.Error()}
		} else {
			reply = struct {
				Status string          `json:"status"`
				Result json.RawMessage `json:"result"`
			}{"ok", result}
		}
		var encoded bytes.Buffer
		encoder := json.NewEncoder(&encoded)
		encoder.SetEscapeHTML(false)
		if encodeErr := encoder.Encode(struct {
			Type string `json:"type"`
			ID   string `json:"id"`
			Data any    `json:"data"`
		}{"host_reply", requestID, reply}); encodeErr != nil {
			i.appendDiagnostic(fmt.Sprintf("failed to encode host request reply for %s: %v", requestID, encodeErr))
			return
		}
		frame := json.RawMessage(kernelSerdeJSONEscapes(bytes.TrimSuffix(encoded.Bytes(), []byte("\n"))))
		if writeReply == nil {
			i.appendDiagnostic(fmt.Sprintf("failed to send host request reply for %s: kernel writer unavailable", requestID))
			return
		}
		if writeErr := writeReply(frame); writeErr != nil {
			i.appendDiagnostic(fmt.Sprintf("failed to send host request reply for %s: %v", requestID, writeErr))
		}
	}()
}
func (i *Inner) handleHostRequest(data json.RawMessage) (json.RawMessage, error) {
	obj := decodeJSONMap(data)
	if obj == nil {
		return nil, fmt.Errorf("host request payload must be an object")
	}
	requestType, ok := kernelRawString(obj, "type")
	if !ok || requestType == "" {
		return nil, fmt.Errorf("host request payload must have a string type")
	}
	if requestType == EndTurnRequestType {
		i.guardedMu.Lock()
		execution := i.guarded.activeExecution
		i.guardedMu.Unlock()
		if execution == nil {
			return nil, fmt.Errorf("rlm.end_turn has no running cell to end the turn for")
		}
		execution.buffersMu.Lock()
		defer execution.buffersMu.Unlock()
		if execution.buffers.settled {
			return nil, fmt.Errorf("rlm.end_turn arrived after its cell settled")
		}
		execution.buffers.endedTurn = true
		return json.RawMessage(`{"endedTurn":true}`), nil
	}
	handler, ok := i.options.HostHandlers.Get(requestType)
	if !ok {
		return nil, fmt.Errorf("host request type %q is not available in this session", requestType)
	}
	return handler(HostRequestPayload{Data: append(json.RawMessage(nil), data...)})
}
func (i *Inner) waitForHostRequestsToSettle(timeoutMS uint64) {
	done := make(chan struct{})
	go func() { i.hostRequests.Wait(); close(done) }()
	timer := time.NewTimer(time.Duration(timeoutMS) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		i.appendDiagnostic(fmt.Sprintf("timed out waiting %dms for host request task(s) during shutdown", timeoutMS))
	}
}
func (i *Inner) waitForKernelExit() {
	i.childMu.Lock()
	child := i.child
	i.childMu.Unlock()
	if child != nil {
		<-child.exit
	}
}
