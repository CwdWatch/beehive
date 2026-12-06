package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
)

const (
	PARSE_ERROR      int64 = -32700
	INVALID_REQUEST  int64 = -32600
	METHOD_NOT_FOUND int64 = -32601
	INVALID_PARAMS   int64 = -32602
	INTERNAL_ERROR   int64 = -32603
)

type Incoming struct {
	Request bool
	ID      any
	Method  string
	Params  any
}

func ParseLine(line string) (Incoming, map[string]any) {
	var value any
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &value); err != nil {
		return Incoming{}, ErrorResponse(nil, PARSE_ERROR, "Parse error", nil)
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return Incoming{}, ErrorResponse(nil, INVALID_REQUEST, "Invalid Request", nil)
	}
	method, ok := obj["method"].(string)
	if !ok || obj["jsonrpc"] != "2.0" {
		return Incoming{}, ErrorResponse(nil, INVALID_REQUEST, "Invalid Request", nil)
	}
	params, ok := obj["params"]
	if !ok {
		params = map[string]any{}
	}
	id, has := obj["id"]
	if has && id != nil {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			return Incoming{}, ErrorResponse(nil, PARSE_ERROR, "Parse error", nil)
		}
		decoder := json.NewDecoder(strings.NewReader(string(raw["id"])))
		decoder.UseNumber()
		if err := decoder.Decode(&id); err != nil {
			return Incoming{}, ErrorResponse(nil, PARSE_ERROR, "Parse error", nil)
		}
	}
	return Incoming{Request: has && id != nil, ID: id, Method: method, Params: params}, nil
}
func AcpJSONRPCResponse(id, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
}
func ErrorResponse(id any, code int64, message string, data any) map[string]any {
	e := map[string]any{"code": code, "message": message}
	if data != nil {
		e["data"] = data
	}
	return map[string]any{"jsonrpc": "2.0", "id": id, "error": e}
}
func Notification(method string, params any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
}
func MarshalRPC(value any) ([]byte, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("marshal JSON-RPC frame: %w", err)
	}
	return b, nil
}
