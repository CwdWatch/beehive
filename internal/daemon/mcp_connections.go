package daemon

import "encoding/json"

// MCPConnectionSnapshot is the single-read data set returned by get_mcp_connections.
type MCPConnectionSnapshot struct {
	Connections json.RawMessage `json:"connections"`
	Services    json.RawMessage `json:"services"`
	Credentials json.RawMessage `json:"credentials"`
	Diagnostics json.RawMessage `json:"catalogDiagnostics"`
}

// MCPConnectionPayload keeps the roster, service cards, credential rows, and diagnostics together.
func MCPConnectionPayload(snapshot MCPConnectionSnapshot) json.RawMessage {
	normalize := func(raw json.RawMessage, fallback string) json.RawMessage {
		if len(raw) == 0 {
			return json.RawMessage(fallback)
		}
		return raw
	}
	out := struct {
		Connections json.RawMessage `json:"connections"`
		Services    json.RawMessage `json:"services"`
		Credentials json.RawMessage `json:"credentials"`
		Diagnostics json.RawMessage `json:"catalogDiagnostics"`
	}{normalize(snapshot.Connections, "[]"), normalize(snapshot.Services, "[]"), normalize(snapshot.Credentials, "[]"), normalize(snapshot.Diagnostics, "[]")}
	b, _ := json.Marshal(out)
	return b
}
