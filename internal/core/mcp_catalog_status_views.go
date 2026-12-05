package core

import (
	"fmt"
	"os"
	"sort"
	"strings"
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
	var record *McpConnectionRecord
	if exists {
		record = &rec
	}
	if record != nil && record.AttemptID != nil {
		return HttpStatusResult{Status: McpStatusPending, LoginPending: true, SetupHint: strptr("Login in progress. Finish it or remove the account to cancel."), Record: record}
	}
	credential := creds.Get(mcpCredentialKey(o.ConnectionID))
	if o.UsesOAuth && o.BearerTokenEnvVar == nil {
		if err := oauthGrantUsable(credential, o.Endpoint); err == nil {
			switch {
			case record == nil:
				return HttpStatusResult{Status: McpStatusPending, SetupHint: strptr("Credentials stored; connection verification pending."), Record: record}
			case record.Status == McpConnectionConnected:
				return HttpStatusResult{Status: McpStatusConnected, Record: record}
			case record.Status == McpConnectionPending:
				return HttpStatusResult{Status: McpStatusPending, SetupHint: record.LastError, Record: record}
			default:
				return HttpStatusResult{Status: McpStatusError, SetupHint: record.LastError, Record: record}
			}
		} else {
			reason := OAuthGrantUsabilityReason(err.Error())
			if reason == OAuthUnbound || reason == OAuthCrossEndpoint {
				return HttpStatusResult{Status: McpStatusError, SetupHint: strptr("Stored credentials are not bound to this endpoint. Reconnect required."), Record: record}
			}
			if reason == OAuthExpiredNoRefresh {
				return HttpStatusResult{Status: McpStatusError, SetupHint: strptr("Stored credentials expired without a refresh token. Reconnect required."), Record: record}
			}
			if record != nil && record.Status == McpConnectionPending {
				return HttpStatusResult{Status: McpStatusNotConnected, SetupHint: strptr("Account settings kept. Connect to finish setup, or remove the account."), Record: record}
			}
			if record != nil {
				return HttpStatusResult{Status: McpStatusError, SetupHint: strptr("Stored credentials are missing. Reconnect required."), Record: record}
			}
			return HttpStatusResult{Status: McpStatusNotConnected, Record: record}
		}
	}
	if o.BearerTokenEnvVar != nil {
		name := *o.BearerTokenEnvVar
		if strings.TrimSpace(os.Getenv(name)) == "" {
			if record != nil {
				return HttpStatusResult{Status: McpStatusError, SetupHint: strptr(fmt.Sprintf("The %s environment variable is no longer set. Reconnect required.", name)), Record: record}
			}
			return HttpStatusResult{Status: McpStatusNotConnected, SetupHint: strptr(fmt.Sprintf("Set the %s environment variable to use this server.", name)), Record: record}
		}
		return recordDriven(record)
	}
	if o.StaticToken {
		if err := mcpStaticTokenUsable(credential, o.Endpoint); err != nil {
			reason := McpStaticTokenUsabilityReason(err.Error())
			if reason == McpStaticTokenUnbound || reason == McpStaticTokenCrossEndpoint {
				return HttpStatusResult{Status: McpStatusError, SetupHint: strptr("Stored credentials are not bound to this endpoint. Reconnect required."), Record: record}
			}
			if record != nil {
				return HttpStatusResult{Status: McpStatusError, SetupHint: strptr("Stored credentials are missing. Reconnect required."), Record: record}
			}
			return HttpStatusResult{Status: McpStatusNotConnected, Record: record}
		}
		return recordDriven(record)
	}
	if o.DeclaredNoAuth {
		return HttpStatusResult{Status: McpStatusConnected, Record: record}
	}
	return HttpStatusResult{Status: McpStatusNotConnected, Record: record}
}

func recordDriven(record *McpConnectionRecord) HttpStatusResult {
	switch {
	case record == nil:
		return HttpStatusResult{Status: McpStatusPending, SetupHint: strptr("Bearer token present; connection verification pending.")}
	case record.Status == McpConnectionConnected:
		return HttpStatusResult{Status: McpStatusConnected, Record: record}
	case record.Status == McpConnectionPending:
		return HttpStatusResult{Status: McpStatusPending, SetupHint: record.LastError, Record: record}
	default:
		return HttpStatusResult{Status: McpStatusError, SetupHint: record.LastError, Record: record}
	}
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
	catalogEndpoint := service.Transport.Endpoint()
	if catalogEndpoint == nil {
		return []McpAccountState{}
	}
	usesOAuth := service.AuthStrategy == AuthOauth || service.AuthStrategy == AuthUnknown
	staticToken := isPasteableTokenService(service)
	ids := []string{service.ServiceID}
	aliases := make([]string, 0)
	for _, record := range records {
		if record.ServiceID == service.ServiceID && record.ConnectionID != service.ServiceID {
			aliases = append(aliases, record.ConnectionID)
		}
	}
	sort.Strings(aliases)
	ids = append(ids, aliases...)
	out := make([]McpAccountState, 0, len(ids))
	for _, id := range ids {
		record, hasRecord := records[id]
		var recordPtr *McpConnectionRecord
		if hasRecord {
			recordPtr = &record
		}
		credential := creds.Get(mcpCredentialKey(id))
		eligibility := mcpLoginEligibility(id, &service, nil, nil, recordPtr, credential, false, false)
		endpoint := *catalogEndpoint
		if eligibility.Repair && eligibility.Endpoint != nil && hasRecord {
			endpoint = *eligibility.Endpoint
		}
		state := httpConnectionStatus(HttpStatusOptions{ConnectionID: id, Endpoint: endpoint, UsesOAuth: usesOAuth, StaticToken: staticToken}, creds, records)
		if state.Status != McpStatusNotConnected || state.Record != nil {
			var toolCount *int
			var verifiedAt *uint64
			var lastError *string
			if state.Record != nil {
				toolCount = state.Record.ToolCount
				verifiedAt = state.Record.VerifiedAt
				lastError = state.Record.LastError
			}
			out = append(out, McpAccountState{ConnectionID: id, LoginPending: state.LoginPending, Status: state.Status, SetupHint: state.SetupHint, ToolCount: toolCount, VerifiedAt: verifiedAt, LastError: lastError})
		}
	}
	return out
}
