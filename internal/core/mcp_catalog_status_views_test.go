package core

import (
	"testing"
	"time"
)

func TestHTTPConnectionStatusTreatsCredentialsAsUnverifiedAndStalePendingAsDisconnected(t *testing.T) {
	endpoint := "https://service.example/mcp"
	credential := AuthCredential{Type: "oauth", Access: "token", Endpoint: &endpoint, Expires: time.Now().Add(time.Minute).UnixMilli()}
	credentials := SnapshotCredentials{Credentials: map[string]AuthCredential{mcpCredentialKey("svc"): credential}}
	stored := httpConnectionStatus(HttpStatusOptions{ConnectionID: "svc", Endpoint: endpoint, UsesOAuth: true}, credentials, map[string]McpConnectionRecord{})
	if stored.Status != McpStatusPending || stored.SetupHint == nil || *stored.SetupHint != "Credentials stored; connection verification pending." {
		t.Fatalf("stored grant state = %#v", stored)
	}

	records := map[string]McpConnectionRecord{"svc": {ConnectionID: "svc", ServiceID: "svc", Status: McpConnectionPending}}
	stale := httpConnectionStatus(HttpStatusOptions{ConnectionID: "svc", Endpoint: endpoint, UsesOAuth: true}, EmptySnapshotCredentials(), records)
	if stale.Status != McpStatusNotConnected || stale.SetupHint == nil || *stale.SetupHint != "Account settings kept. Connect to finish setup, or remove the account." {
		t.Fatalf("stale account state = %#v", stale)
	}
}

func TestCatalogPluginViewReportsPendingLogin(t *testing.T) {
	endpoint := "https://service.example/mcp"
	service := McpServiceDescriptor{ServiceID: "svc", Transport: DescriptorTransport{Kind: "http", URL: endpoint}, AuthStrategy: AuthOauth}
	records := map[string]McpConnectionRecord{"svc": {ConnectionID: "svc", ServiceID: "svc", AttemptID: strptr("attempt")}}
	view := baseCatalogServiceView(service, EmptySnapshotCredentials(), records, true)
	if view.LoginPending == nil || !*view.LoginPending {
		t.Fatalf("catalog view loginPending = %v, want true", view.LoginPending)
	}
}

func TestAccountStatesUseInstalledEndpointForRepair(t *testing.T) {
	oldEndpoint := "https://old.example/mcp"
	credential := AuthCredential{Type: "oauth", Access: "token", Endpoint: &oldEndpoint, Expires: time.Now().Add(time.Minute).UnixMilli()}
	credentials := SnapshotCredentials{Credentials: map[string]AuthCredential{mcpCredentialKey("svc"): credential}}
	records := map[string]McpConnectionRecord{"svc": {ConnectionID: "svc", ServiceID: "svc", Endpoint: oldEndpoint, Status: McpConnectionConnected}}
	service := McpServiceDescriptor{ServiceID: "svc", Transport: DescriptorTransport{Kind: "http", URL: "https://new.example/mcp"}, AuthStrategy: AuthOauth, LegacyBuiltin: true}
	states := accountStatesFor(service, credentials, records)
	if len(states) != 1 || states[0].Status != McpStatusConnected {
		t.Fatalf("account states = %#v", states)
	}
}

func TestAccountStatesWithoutEndpointAreEmptySlice(t *testing.T) {
	service := McpServiceDescriptor{ServiceID: "svc"}
	states := accountStatesFor(service, EmptySnapshotCredentials(), map[string]McpConnectionRecord{})
	if states == nil || len(states) != 0 {
		t.Fatalf("account states = %#v, want non-nil empty slice", states)
	}
}

func TestAccountStatesUseRecordConnectionIDForAliases(t *testing.T) {
	endpoint := "https://service.example/mcp"
	credential := AuthCredential{Type: "oauth", Access: "token", Endpoint: &endpoint, Expires: time.Now().Add(time.Minute).UnixMilli()}
	credentials := SnapshotCredentials{Credentials: map[string]AuthCredential{mcpCredentialKey("alias"): credential}}
	records := map[string]McpConnectionRecord{"storage-key": {ConnectionID: "alias", ServiceID: "svc", Status: McpConnectionPending}}
	service := McpServiceDescriptor{ServiceID: "svc", Transport: DescriptorTransport{Kind: "http", URL: endpoint}, AuthStrategy: AuthOauth}
	states := accountStatesFor(service, credentials, records)
	if len(states) != 1 || states[0].ConnectionID != "alias" || states[0].Status != McpStatusPending {
		t.Fatalf("account states = %#v", states)
	}
}
