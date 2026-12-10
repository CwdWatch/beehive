package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

const REPLProtocolVersion uint64 = 3

type Request struct {
	Type             string          `json:"type"`
	Code             string          `json:"code,omitempty"`
	Data             json.RawMessage `json:"data,omitempty"`
	Path             string          `json:"path,omitempty"`
	ManifestPath     string          `json:"manifest_path,omitempty"`
	MaxBytes         uint64          `json:"max_bytes,omitempty"`
	MaxVariableBytes uint64          `json:"max_variable_bytes,omitempty"`
	PruneOversized   bool            `json:"prune_oversized,omitempty"`
	Servers          []string        `json:"servers,omitempty"`
	TimeoutMS        uint64          `json:"timeout_ms,omitempty"`
}

func (r Request) TypeName() string        { return r.Type }
func (r Request) ToJSON() ([]byte, error) { return json.Marshal(r) }
func (r Request) MarshalJSON() ([]byte, error) {
	switch r.Type {
	case "execute":
		return json.Marshal(struct {
			Type string `json:"type"`
			Code string `json:"code"`
		}{r.Type, r.Code})
	case "interrupt", "list_names", "shutdown":
		return json.Marshal(struct {
			Type string `json:"type"`
		}{r.Type})
	case "host_reply":
		d := r.Data
		if len(d) == 0 {
			d = json.RawMessage("null")
		}
		return json.Marshal(struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}{r.Type, d})
	case "snapshot":
		return json.Marshal(struct {
			Type             string `json:"type"`
			Path             string `json:"path"`
			ManifestPath     string `json:"manifest_path"`
			MaxBytes         uint64 `json:"max_bytes"`
			MaxVariableBytes uint64 `json:"max_variable_bytes"`
			PruneOversized   bool   `json:"prune_oversized"`
		}{r.Type, r.Path, r.ManifestPath, r.MaxBytes, r.MaxVariableBytes, r.PruneOversized})
	case "restore":
		return json.Marshal(struct {
			Type             string `json:"type"`
			Path             string `json:"path"`
			MaxBytes         uint64 `json:"max_bytes"`
			MaxVariableBytes uint64 `json:"max_variable_bytes"`
		}{r.Type, r.Path, r.MaxBytes, r.MaxVariableBytes})
	case "mcp_status":
		servers := r.Servers
		if servers == nil {
			servers = []string{}
		}
		return json.Marshal(struct {
			Type      string   `json:"type"`
			Servers   []string `json:"servers"`
			TimeoutMS uint64   `json:"timeout_ms"`
		}{r.Type, servers, r.TimeoutMS})
	default:
		return nil, fmt.Errorf("unknown kernel request type: %s", r.Type)
	}
}

type Event struct {
	Kind       string
	Protocol   int64
	ID         *string
	ToolCallID string
	Text       string
	Data       json.RawMessage
	Ename      string
	Evalue     string
	Traceback  []string
	Fields     json.RawMessage
}

func (e Event) EventKind() string { return e.Kind }

func ParseEvent(line string) (Event, error) {
	if !json.Valid([]byte(line)) {
		return Event{}, fmt.Errorf("unparseable protocol line: %s", clipProtocol(line))
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &obj); err != nil || obj == nil {
		return Event{}, fmt.Errorf("non-object protocol line: %s", clipProtocol(line))
	}
	var kind string
	if json.Unmarshal(obj["event"], &kind) != nil {
		return Event{}, fmt.Errorf("unknown protocol event: %s", clipProtocol(line))
	}
	switch kind {
	case "ready", "stdout", "stderr", "result", "display", "host_request", "error", "done":
	default:
		return Event{}, fmt.Errorf("unknown protocol event: %s", clipProtocol(line))
	}
	e := Event{Kind: kind, Data: json.RawMessage("null")}
	if raw, ok := obj["id"]; ok && kind != "ready" {
		var id *string
		if json.Unmarshal(raw, &id) == nil {
			e.ID = id
		}
	}
	readString := func(key string, fallback string) string {
		var v *string
		if json.Unmarshal(obj[key], &v) != nil || v == nil {
			return fallback
		}
		return *v
	}
	switch kind {
	case "ready":
		e.Protocol = -1
		var protocol *int64
		if json.Unmarshal(obj["protocol"], &protocol) == nil && protocol != nil {
			e.Protocol = *protocol
		}
	case "stdout", "stderr", "result":
		e.Text = readString("text", "")
		if kind == "result" && e.ID == nil {
			return Event{}, fmt.Errorf("result frame without id: %s", clipProtocol(line))
		}
	case "display", "host_request":
		if kind == "host_request" {
			e.ToolCallID = readString("toolCallId", "")
		}
		if v, ok := obj["data"]; ok && len(v) > 0 {
			var compact bytes.Buffer
			if json.Compact(&compact, v) == nil {
				e.Data = append(json.RawMessage(nil), compact.Bytes()...)
			}
		}
		if kind == "host_request" && e.ID == nil {
			return Event{}, fmt.Errorf("host_request frame without id: %s", clipProtocol(line))
		}
	case "error":
		e.Traceback = []string{}
		e.Ename = readString("ename", "Error")
		e.Evalue = readString("evalue", "")
		var rawTraceback []json.RawMessage
		if json.Unmarshal(obj["traceback"], &rawTraceback) == nil {
			for _, raw := range rawTraceback {
				var frame *string
				if json.Unmarshal(raw, &frame) == nil && frame != nil {
					e.Traceback = append(e.Traceback, *frame)
				}
			}
		}
	case "done":
		if e.ID == nil {
			return Event{}, fmt.Errorf("done frame without id: %s", clipProtocol(line))
		}
		var compact bytes.Buffer
		if json.Compact(&compact, []byte(line)) == nil {
			e.Fields = compact.Bytes()
		}
	}
	return e, nil
}
func clipProtocol(s string) string {
	r := []rune(s)
	if len(r) > 200 {
		return string(r[:200])
	}
	return strings.Clone(s)
}
