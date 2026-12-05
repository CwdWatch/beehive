package core

import (
	"fmt"
	"strings"
	"testing"
)

func TestResolveMcpServiceCatalogCapsDiscoveryButKeepsInstalledServices(t *testing.T) {
	entries := make([]McpServiceEntry, 510)
	for index := range entries {
		id := fmt.Sprintf("discovery-%03d", index)
		entries[index] = McpServiceEntry{Server: id, Service: id, Label: id, URL: "https://example.com/mcp", Transport: McpServiceTransport{Type: "http", URL: "https://example.com/mcp"}}
	}
	result := ResolveMcpServiceCatalog(nil, entries, nil)
	if len(result.Descriptors) != MaxTotalCatalogEntries {
		t.Fatalf("catalog size = %d, want %d", len(result.Descriptors), MaxTotalCatalogEntries)
	}
	ids := make(map[string]bool, len(result.Descriptors))
	for _, descriptor := range result.Descriptors {
		ids[descriptor.ServiceID] = true
	}
	if !ids["linear"] || !ids["notion"] {
		t.Fatalf("legacy built-ins were trimmed: %#v", ids)
	}
	if len(result.Diagnostics) == 0 || !strings.Contains(result.Diagnostics[len(result.Diagnostics)-1], "catalog discovery capped") {
		t.Fatalf("cap diagnostic missing: %#v", result.Diagnostics)
	}
}

func TestResolveMcpServiceCatalogPinsRemovedService(t *testing.T) {
	record := McpConnectionRecord{ConnectionID: "gone", ServiceID: "gone", Label: "Gone", Endpoint: "https://gone.example/mcp"}
	result := ResolveMcpServiceCatalog(nil, nil, []McpConnectionRecord{record})
	var descriptor *McpServiceDescriptor
	for i := range result.Descriptors {
		if result.Descriptors[i].ServiceID == record.ServiceID {
			descriptor = &result.Descriptors[i]
			break
		}
	}
	if descriptor == nil {
		t.Fatalf("pinned service missing from descriptors: %#v", result.Descriptors)
	}
	if descriptor.ServiceID != "gone" || !descriptor.PinnedFromRecord || descriptor.Transport.Endpoint() == nil || *descriptor.Transport.Endpoint() != record.Endpoint || descriptor.ClientRegistration == nil || *descriptor.ClientRegistration != ClientRegistrationUnknown || descriptor.Setup.Status != SetupReady || descriptor.Aliases == nil || descriptor.ReviewedScopes == nil || descriptor.Setup.Fields == nil {
		t.Fatalf("pinned descriptor does not preserve the Rust defaults: %#v", descriptor)
	}
}
