package core

import (
	"fmt"
	"path/filepath"
)

type McpServiceDescriptor struct {
	ServiceID          string
	Label              string
	Aliases            []string
	Description        *string
	Category           *string
	Publisher          *string
	Brand              *string
	DocsURL            *string
	Homepage           *string
	Transport          DescriptorTransport
	AuthStrategy       AuthStrategy
	ClientRegistration *ClientRegistration
	ReviewedScopes     []string
	Setup              DescriptorSetup
	MetadataReviewed   bool
	LegacyBuiltin      bool
	LocalSource        bool
	PinnedFromRecord   bool
}
type DescriptorTransport struct {
	Kind string
	URL  string
}

func (t DescriptorTransport) Endpoint() *string {
	if t.Kind == "http" || t.Kind == "sse" {
		return &t.URL
	}
	return nil
}

type DescriptorSetup struct {
	Status SetupStatus
	Reason *string
	Fields []McpSetupField
}
type McpCatalogResolution struct {
	Descriptors []McpServiceDescriptor
	Diagnostics []string
}
type LocalCatalogSource struct {
	Path     string
	Declared bool
}

const MaxTotalCatalogEntries = 500

func descriptorFromEntry(e McpServiceEntry, local bool) McpServiceDescriptor {
	brand := strptr(e.Service)
	if e.Service == e.Server {
		brand = nil
	}
	t := DescriptorTransport{Kind: "other"}
	switch e.Transport.Type {
	case "http":
		if e.URL != "" {
			t = DescriptorTransport{Kind: "http", URL: e.Transport.URL}
		}
	case "sse":
		t = DescriptorTransport{Kind: "sse", URL: e.Transport.URL}
	case "http-template":
		t.Kind = "http-template"
	case "stdio":
		t.Kind = "stdio"
	}
	scopes := append([]string{}, e.Auth.ReviewedScopes...)
	fields := append([]McpSetupField{}, e.Setup.Fields...)
	reviewed := e.Verification.Status == VerificationStatus("metadata-reviewed")
	return McpServiceDescriptor{ServiceID: e.Server, Label: e.Label, Aliases: append([]string{}, e.Aliases...), Description: e.Description, Category: e.Category, Publisher: e.Publisher, Brand: brand, DocsURL: e.DocsURL, Homepage: e.Homepage, Transport: t, AuthStrategy: e.Auth.Strategy, ClientRegistration: &e.Auth.ClientRegistration, ReviewedScopes: scopes, Setup: DescriptorSetup{Status: e.Setup.Status, Reason: e.Setup.Reason, Fields: fields}, MetadataReviewed: reviewed, LegacyBuiltin: e.LegacyBuiltin, LocalSource: local}
}
func strptr(s string) *string { return &s }
func ResolveMcpServiceCatalog(sources []LocalCatalogSource, remote []McpServiceEntry, records []McpConnectionRecord) McpCatalogResolution {
	result := McpCatalogResolution{Descriptors: make([]McpServiceDescriptor, 0), Diagnostics: make([]string, 0)}
	byID := map[string]McpServiceDescriptor{}
	add := func(e McpServiceEntry, local bool) {
		if _, ok := byID[e.Server]; ok {
			result.Diagnostics = append(result.Diagnostics, fmt.Sprintf("Duplicate MCP service id %q; the first source wins.", e.Server))
			return
		}
		descriptor := descriptorFromEntry(e, local)
		byID[e.Server] = descriptor
		result.Descriptors = append(result.Descriptors, descriptor)
	}
	builtins := CompiledBuiltinServices()
	reserved := map[string]string{}
	for _, entry := range builtins {
		reserved[entry.Server] = entry.Label
		add(entry, false)
	}
	for _, source := range sources {
		loaded, err := LoadLocalServiceCatalog(source.Path, reserved)
		if err != nil {
			message := []rune(err.Error())
			if len(message) == 0 {
				message = []rune("unknown error")
			} else if len(message) > 200 {
				message = message[:200]
			}
			result.Diagnostics = append(result.Diagnostics, fmt.Sprintf("MCP catalog source failed to load: %s: %s", source.Path, string(message)))
			continue
		}
		if loaded.Path == nil {
			if source.Declared {
				result.Diagnostics = append(result.Diagnostics, "Declared MCP catalog source not found: "+source.Path)
			}
			continue
		}
		for _, entry := range loaded.Entries {
			add(entry, true)
		}
	}
	for _, entry := range remote {
		add(entry, false)
	}
	for _, record := range records {
		if _, exists := byID[record.ServiceID]; exists {
			continue
		}
		registration := ClientRegistrationUnknown
		descriptor := McpServiceDescriptor{
			ServiceID: record.ServiceID, Label: record.Label, Aliases: []string{},
			Transport: DescriptorTransport{Kind: "http", URL: record.Endpoint}, AuthStrategy: AuthStrategy("oauth"),
			ClientRegistration: &registration, ReviewedScopes: []string{},
			Setup: DescriptorSetup{Status: SetupReady, Fields: []McpSetupField{}}, PinnedFromRecord: true,
		}
		byID[record.ServiceID] = descriptor
		result.Descriptors = append(result.Descriptors, descriptor)
	}
	if len(result.Descriptors) > MaxTotalCatalogEntries {
		installed := make(map[string]struct{}, len(records))
		for _, record := range records {
			installed[record.ServiceID] = struct{}{}
		}
		kept := make([]McpServiceDescriptor, 0)
		fill := make([]McpServiceDescriptor, 0)
		ignored := 0
		for _, descriptor := range result.Descriptors {
			_, isInstalled := installed[descriptor.ServiceID]
			if isInstalled || descriptor.LegacyBuiltin {
				kept = append(kept, descriptor)
			} else if len(kept)+len(fill) < MaxTotalCatalogEntries {
				fill = append(fill, descriptor)
			} else {
				ignored++
			}
		}
		suffix := ""
		if len(kept) > MaxTotalCatalogEntries {
			suffix = fmt.Sprintf(" (retained inventory alone exceeded the cap: %d kept)", len(kept))
		}
		result.Diagnostics = append(result.Diagnostics, fmt.Sprintf("MCP service catalog discovery capped at %d entries; %d entries were ignored. Installed connections and built-in services are always kept%s.", MaxTotalCatalogEntries, ignored, suffix))
		result.Descriptors = append(kept, fill...)
	}
	return result
}
func DefaultLocalCatalogSource(agentDir string) LocalCatalogSource {
	return LocalCatalogSource{Path: filepath.Join(agentDir, "mcp-services.json")}
}
