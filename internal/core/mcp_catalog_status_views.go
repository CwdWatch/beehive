package core

import (
	"fmt"
	"os"
	"time"
)

type McpConnectionViewStatus string

const (
	McpStatusConnected     McpConnectionViewStatus = "connected"
	McpStatusPending       McpConnectionViewStatus = "pending"
	McpStatusNotConnected  McpConnectionViewStatus = "not_connected"
	McpStatusSetupRequired McpConnectionViewStatus = "setup_required"
	McpStatusDisabled      McpConnectionViewStatus = "disabled"
	McpStatusError         McpConnectionViewStatus = "error"
)

func (s McpConnectionViewStatus) AsString() string { return string(s) }

type SnapshotCredentials struct{ Credentials map[string]AuthCredential }

func EmptySnapshotCredentials() SnapshotCredentials {
	return SnapshotCredentials{Credentials: map[string]AuthCredential{}}
}
func (s SnapshotCredentials) Get(k string) *AuthCredential {
	v, ok := s.Credentials[k]
	if !ok {
		return nil
	}
	return &v
}

type HttpStatusOptions struct {
	ConnectionID, Endpoint      string
	UsesOAuth                   bool
	BearerTokenEnvVar           *string
	StaticToken, DeclaredNoAuth bool
}
type HttpStatusResult struct {
	Status       McpConnectionViewStatus
	LoginPending bool
	SetupHint    *string
	Record       *McpConnectionRecord
}

func httpConnectionStatus(o HttpStatusOptions, creds SnapshotCredentials, records map[string]McpConnectionRecord) HttpStatusResult {
	rec, exists := records[o.ConnectionID]
	var rp *McpConnectionRecord
	if exists {
		rp = &rec
	}
	result := HttpStatusResult{Status: McpStatusNotConnected, Record: rp}
	if exists && rec.AttemptID != nil {
		result.Status = McpStatusPending
		result.LoginPending = true
		result.SetupHint = strptr("Login in progress. Finish it or remove the account to cancel.")
		return result
	}
	key := mcpCredentialKey(o.ConnectionID)
	if o.UsesOAuth && o.BearerTokenEnvVar == nil {
		c := creds.Get(key)
		if c == nil || c.Type != "oauth" || c.Access == "" {
			if exists {
				result.Status = McpStatusError
				result.SetupHint = strptr("Stored credentials are missing. Reconnect required.")
			}
			return result
		}
		if c.Endpoint == nil || *c.Endpoint != o.Endpoint {
			result.Status = McpStatusError
			result.SetupHint = strptr("Stored credentials are not bound to this endpoint. Reconnect required.")
			return result
		}
		if c.Expires > 0 && c.Expires <= time.Now().UnixMilli() && (c.Refresh == nil || *c.Refresh == "") {
			result.Status = McpStatusError
			result.SetupHint = strptr("Stored credentials expired without a refresh token. Reconnect required.")
			return result
		}
	}
	if o.BearerTokenEnvVar != nil {
		v := os.Getenv(*o.BearerTokenEnvVar)
		if v == "" {
			result.SetupHint = strptr(fmt.Sprintf("Set the %s environment variable to use this server.", *o.BearerTokenEnvVar))
			if exists {
				result.Status = McpStatusError
				result.SetupHint = strptr(fmt.Sprintf("The %s environment variable is no longer set. Reconnect required.", *o.BearerTokenEnvVar))
			}
			return result
		}
	}
	if o.StaticToken {
		c := creds.Get(key)
		if c == nil || c.Type != "mcp_static_token" || c.Bearer == "" {
			if exists {
				result.Status = McpStatusError
				result.SetupHint = strptr("Stored credentials are missing. Reconnect required.")
			}
			return result
		}
		if c.Endpoint == nil || *c.Endpoint != o.Endpoint {
			result.Status = McpStatusError
			result.SetupHint = strptr("Stored credentials are not bound to this endpoint. Reconnect required.")
			return result
		}
	}
	if exists {
		result.Status = McpConnectionViewStatus(rec.Status)
		if rec.Status == McpConnectionConnected && (!o.UsesOAuth && !o.StaticToken && o.BearerTokenEnvVar == nil || o.UsesOAuth || o.StaticToken || o.BearerTokenEnvVar != nil) {
			result.Status = McpStatusConnected
		}
		if rec.Status == McpConnectionPending {
			result.Status = McpStatusPending
		}
		if rec.Status == McpConnectionError {
			result.Status = McpStatusError
		}
		if rec.LastError != nil {
			result.SetupHint = rec.LastError
		}
		return result
	}
	if o.DeclaredNoAuth {
		result.Status = McpStatusNotConnected
	}
	return result
}

type McpAccountState struct {
	ConnectionID string
	LoginPending bool
	Status       McpConnectionViewStatus
	SetupHint    *string
	ToolCount    *int
	VerifiedAt   *uint64
	LastError    *string
}

func accountStatesFor(service McpServiceDescriptor, creds SnapshotCredentials, records map[string]McpConnectionRecord) []McpAccountState {
	endpoint := service.Transport.Endpoint()
	if endpoint == nil {
		return nil
	}
	ids := []string{service.ServiceID}
	for id, r := range records {
		if r.ServiceID == service.ServiceID && id != service.ServiceID {
			ids = append(ids, id)
		}
	}
	out := make([]McpAccountState, 0, len(ids))
	for _, id := range ids {
		res := httpConnectionStatus(HttpStatusOptions{ConnectionID: id, Endpoint: *endpoint, UsesOAuth: service.AuthStrategy == AuthStrategy("oauth") || service.AuthStrategy == AuthStrategy("unknown")}, creds, records)
		if res.Status != McpStatusNotConnected || res.Record != nil {
			var tc *int
			var va *uint64
			var le *string
			if res.Record != nil {
				tc = res.Record.ToolCount
				va = res.Record.VerifiedAt
				le = res.Record.LastError
			}
			out = append(out, McpAccountState{ConnectionID: id, LoginPending: res.LoginPending, Status: res.Status, SetupHint: res.SetupHint, ToolCount: tc, VerifiedAt: va, LastError: le})
		}
	}
	return out
}
