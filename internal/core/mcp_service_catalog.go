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
	switch x := e.Transport.(type) {
	case McpServiceTransportHttp:
		t = DescriptorTransport{Kind: "http", URL: x.URL}
		if e.URL == "" {
			t.Kind = "other"
		}
	case McpServiceTransportSse:
		t = DescriptorTransport{Kind: "sse", URL: x.URL}
	case McpServiceTransportHttpTemplate:
		t.Kind = "http-template"
	case McpServiceTransportStdio:
		t.Kind = "stdio"
	}
	scopes := e.Auth.ReviewedScopes
	fields := e.Setup.Fields
	reviewed := e.Verification.Status == VerificationStatus("metadata-reviewed")
	return McpServiceDescriptor{ServiceID: e.Server, Label: e.Label, Aliases: e.Aliases, Description: e.Description, Category: e.Category, Publisher: e.Publisher, Brand: brand, DocsURL: e.DocsURL, Homepage: e.Homepage, Transport: t, AuthStrategy: e.Auth.Strategy, ClientRegistration: &e.Auth.ClientRegistration, ReviewedScopes: scopes, Setup: DescriptorSetup{Status: e.Setup.Status, Reason: e.Setup.Reason, Fields: fields}, MetadataReviewed: reviewed, LegacyBuiltin: e.LegacyBuiltin, LocalSource: local}
}
func strptr(s string) *string { return &s }
func ResolveMcpServiceCatalog(sources []LocalCatalogSource, remote []McpServiceEntry, records []McpConnectionRecord) McpCatalogResolution {
	result := McpCatalogResolution{}
	byID := map[string]McpServiceDescriptor{}
	add := func(e McpServiceEntry, local bool) {
		if _, ok := byID[e.Server]; ok {
			result.Diagnostics = append(result.Diagnostics, fmt.Sprintf("Duplicate MCP service id %q; the first source wins.", e.Server))
			return
		}
		byID[e.Server] = descriptorFromEntry(e, local)
		result.Descriptors = append(result.Descriptors, byID[e.Server])
	}
	builtins := CompiledBuiltinServices()
	reserved := map[string]string{}
	for _, e := range builtins {
		reserved[e.Server] = e.Label
		add(e, false)
	}
	for _, s := range sources {
		loaded, err := LoadLocalServiceCatalog(s.Path, reserved)
		if err != nil {
			msg := err.Error()
			if len(msg) > 200 {
				msg = msg[:200]
			}
			result.Diagnostics = append(result.Diagnostics, fmt.Sprintf("MCP catalog source failed to load: %s: %s", s.Path, msg))
			continue
		}
		if loaded.Path == nil {
			if s.Declared {
				result.Diagnostics = append(result.Diagnostics, "Declared MCP catalog source not found: "+s.Path)
			}
			continue
		}
		for _, e := range loaded.Entries {
			add(e, true)
		}
	}
	for _, e := range remote {
		add(e, false)
	}
	for _, r := range records {
		if _, ok := byID[r.ServiceID]; ok {
			continue
		}
		d := McpServiceDescriptor{ServiceID: r.ServiceID, Label: r.Label, Transport: DescriptorTransport{Kind: "http", URL: r.Endpoint}, AuthStrategy: AuthStrategy("oauth"), LegacyBuiltin: false, PinnedFromRecord: true, Setup: DescriptorSetup{Status: SetupStatus("ready")}}
		byID[r.ServiceID] = d
		result.Descriptors = append(result.Descriptors, d)
	}
	_ = strings.TrimSpace
	_ = filepath.Join
	return result
}
func DefaultLocalCatalogSource(agentDir string) LocalCatalogSource {
	return LocalCatalogSource{Path: filepath.Join(agentDir, "mcp-services.json")}
}
