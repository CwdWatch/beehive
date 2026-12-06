package core

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestPluginViewJSONIncludesNullOptionalMetadata(t *testing.T) {
	view := BuildPluginViews(McpBuildViewsInputs{UserServers: map[string]McpServerConfig{"local": {Type: "stdio"}}})[0]
	data, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"serviceId": "local", "label": "local", "connectionStatus": "connected", "connectable": false,
		"addAccountAllowed": nil, "loginPending": nil, "usesOauth": false, "source": "user",
		"connectionIds": []any{"local"}, "pasteToken": nil, "aliases": nil, "description": nil,
		"category": nil, "publisher": nil, "docsUrl": nil, "setupHint": nil, "unverified": nil,
		"verifiedAt": nil, "toolCount": nil,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("plugin JSON = %#v, want %#v", got, want)
	}
}

func TestMcpLoginEligibilityUsesApprovedEndpointForRepair(t *testing.T) {
	endpoint := "https://approved.example/mcp"
	credential := &AuthCredential{Type: "oauth", Access: "access", Endpoint: &endpoint}
	got := mcpLoginEligibility("svc", nil, nil, nil, nil, credential, true, false)
	if !got.Allowed || !got.Repair || got.Endpoint == nil || *got.Endpoint != endpoint {
		t.Fatalf("eligibility = %#v, want approved endpoint repair", got)
	}
}

func TestMcpLoginEligibilityRejectsSettingsManagedBearerAuth(t *testing.T) {
	bearerVar := "MCP_TOKEN"
	config := &McpServerConfig{Type: "http", URL: "https://server.example/mcp", BearerTokenEnvVar: &bearerVar}
	got := mcpLoginEligibility("server", nil, config, nil, nil, nil, false, true)
	if got.Allowed || got.SetupHint == nil || *got.SetupHint != "This server uses settings-managed authentication. Manage it through /mcp or settings." {
		t.Fatalf("eligibility = %#v, want settings-managed auth denial", got)
	}
}
func TestBuildPluginViewsUsesBoundCredentialForConnectedAccount(t *testing.T) {
	endpoint := "https://service.example/mcp"
	verifiedAt := uint64(100)
	count := 2
	service := McpServiceDescriptor{ServiceID: "service", Label: "Service", Transport: DescriptorTransport{Kind: "http", URL: endpoint}, AuthStrategy: AuthStrategy("oauth"), Setup: DescriptorSetup{Status: SetupStatus("ready")}, MetadataReviewed: true}
	inputs := McpBuildViewsInputs{
		Services:    []McpServiceDescriptor{service},
		Credentials: SnapshotCredentials{Credentials: map[string]AuthCredential{"mcp:service": {Type: "oauth", Access: "secret", Endpoint: &endpoint, Expires: time.Now().Add(time.Minute).UnixMilli()}}},
		Records:     map[string]McpConnectionRecord{"service": {ConnectionID: "service", ServiceID: "service", Endpoint: endpoint, Status: McpConnectionConnected, VerifiedAt: &verifiedAt, ToolCount: &count}},
	}
	views := BuildPluginViews(inputs)
	if len(views) != 1 || views[0].ConnectionStatus != McpStatusConnected || len(views[0].ConnectionIDs) != 1 || views[0].ConnectionIDs[0] != "service" || views[0].VerifiedAt == nil || *views[0].VerifiedAt != verifiedAt {
		t.Fatalf("plugin views = %#v, want one endpoint-bound connected account", views)
	}
}
