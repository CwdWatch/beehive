package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

type CatalogCounts struct {
	Total                      *uint64 `json:"total,omitempty"`
	HTTP                       *uint64 `json:"http,omitempty"`
	HTTPTemplate               *uint64 `json:"httpTemplate,omitempty"`
	SSE                        *uint64 `json:"sse,omitempty"`
	Stdio                      *uint64 `json:"stdio,omitempty"`
	Ready                      *uint64 `json:"ready,omitempty"`
	RequiresSetup              *uint64 `json:"requiresSetup,omitempty"`
	MetadataReviewed           *uint64 `json:"metadataReviewed,omitempty"`
	OAuthStrategy              *uint64 `json:"oauthStrategy,omitempty"`
	APIKeyStrategy             *uint64 `json:"apiKeyStrategy,omitempty"`
	ReadinessOAuthReady        *uint64 `json:"readinessOauthReady,omitempty"`
	ReadinessUserSetup         *uint64 `json:"readinessUserSetup,omitempty"`
	ReadinessBeehiveRestricted *uint64 `json:"readinessBeehiveRestricted,omitempty"`
	ReadinessUnknown           *uint64 `json:"readinessUnknown,omitempty"`
}
type PluginsCatalog struct {
	Version uint8             `json:"version"`
	Counts  CatalogCounts     `json:"counts"`
	Entries []McpServiceEntry `json:"entries"`
}
type McpServiceEntry struct {
	Server        string                 `json:"server"`
	Service       string                 `json:"service"`
	Label         string                 `json:"label"`
	URL           string                 `json:"url"`
	Description   *string                `json:"description,omitempty"`
	Category      *string                `json:"category,omitempty"`
	Publisher     *string                `json:"publisher,omitempty"`
	Homepage      *string                `json:"homepage,omitempty"`
	DocsURL       *string                `json:"docsUrl,omitempty"`
	PrivacyURL    *string                `json:"privacyUrl,omitempty"`
	SupportURL    *string                `json:"supportUrl,omitempty"`
	Aliases       []string               `json:"aliases"`
	Transport     McpServiceTransport    `json:"transport"`
	Auth          McpServiceAuth         `json:"auth"`
	Setup         McpServiceSetup        `json:"setup"`
	Verification  McpServiceVerification `json:"verification"`
	LegacyBuiltin bool                   `json:"legacyBuiltin"`
	Provenance    []McpServiceProvenance `json:"provenance"`
	OAuth         *McpServiceOauth       `json:"oauth,omitempty"`
}
type McpServiceTransport interface{ isMcpServiceTransport() }
type McpServiceTransportHttp struct {
	URL string `json:"url"`
}
type McpServiceTransportSse struct {
	URL string `json:"url"`
}
type McpServiceTransportHttpTemplate struct {
	Template  string             `json:"template"`
	Variables []TemplateVariable `json:"variables"`
}
type McpServiceTransportStdio struct {
	Servers []StdioServerDef `json:"servers"`
}

func (McpServiceTransportHttp) isMcpServiceTransport()         {}
func (McpServiceTransportSse) isMcpServiceTransport()          {}
func (McpServiceTransportHttpTemplate) isMcpServiceTransport() {}
func (McpServiceTransportStdio) isMcpServiceTransport()        {}
func (e *McpServiceEntry) UnmarshalJSON(data []byte) error {
	type plain McpServiceEntry
	var p struct {
		plain
		Transport json.RawMessage `json:"transport"`
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(p.Transport, &head); err != nil {
		return err
	}
	switch head.Type {
	case "http":
		var x McpServiceTransportHttp
		if err := json.Unmarshal(p.Transport, &x); err != nil {
			return err
		}
		p.plain.Transport = x
	case "sse":
		var x McpServiceTransportSse
		if err := json.Unmarshal(p.Transport, &x); err != nil {
			return err
		}
		p.plain.Transport = x
	case "http-template":
		var x McpServiceTransportHttpTemplate
		if err := json.Unmarshal(p.Transport, &x); err != nil {
			return err
		}
		p.plain.Transport = x
	case "stdio":
		var x McpServiceTransportStdio
		if err := json.Unmarshal(p.Transport, &x); err != nil {
			return err
		}
		p.plain.Transport = x
	default:
		return fmt.Errorf("unknown transport")
	}
	*e = McpServiceEntry(p.plain)
	return nil
}

type TemplateVariable struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}
type StdioServerDef struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}
type McpServiceAuth struct {
	Strategy           AuthStrategy       `json:"strategy"`
	ClientRegistration ClientRegistration `json:"clientRegistration"`
	ReviewedScopes     []string           `json:"reviewedScopes,omitempty"`
}
type AuthStrategy string

const (
	AuthOauth   AuthStrategy = "oauth"
	AuthAPIKey  AuthStrategy = "api_key"
	AuthNone    AuthStrategy = "none"
	AuthUnknown AuthStrategy = "unknown"
)

type ClientRegistration string

const (
	ClientRegistrationDynamic       ClientRegistration = "dynamic"
	ClientRegistrationPreRegistered ClientRegistration = "pre-registered"
	ClientRegistrationUnknown       ClientRegistration = "unknown"
)

type McpServiceSetup struct {
	Status      SetupStatus       `json:"status"`
	Reason      *string           `json:"reason,omitempty"`
	Fields      []McpSetupField   `json:"fields,omitempty"`
	Readiness   *Readiness        `json:"readiness,omitempty"`
	Requirement *SetupRequirement `json:"requirement,omitempty"`
}
type SetupStatus string

const (
	SetupReady         SetupStatus = "ready"
	SetupRequiresSetup SetupStatus = "requires-setup"
)

type Readiness string

const (
	ReadinessOAuthReady        Readiness = "oauth-ready"
	ReadinessUserSetup         Readiness = "user-setup"
	ReadinessBeehiveRestricted Readiness = "beehive-restricted"
	ReadinessUnknown           Readiness = "unknown"
)

type SetupRequirement string
type McpSetupField struct {
	ID            string          `json:"id"`
	Label         string          `json:"label"`
	Description   *string         `json:"description,omitempty"`
	Required      bool            `json:"required"`
	Kind          *SetupFieldKind `json:"kind,omitempty"`
	CredentialSet *string         `json:"credentialSet,omitempty"`
}
type SetupFieldKind string
type McpServiceVerification struct {
	Status VerificationStatus `json:"status"`
}
type VerificationStatus string

const (
	VerificationMetadataReviewed VerificationStatus = "metadata-reviewed"
	VerificationUnverified       VerificationStatus = "unverified"
)

type McpServiceProvenance struct {
	Source     ProvenanceSource `json:"source"`
	Repository *string          `json:"repository,omitempty"`
	Commit     *string          `json:"commit,omitempty"`
	Path       *string          `json:"path,omitempty"`
	URL        *string          `json:"url,omitempty"`
	License    *string          `json:"license,omitempty"`
	Note       *string          `json:"note,omitempty"`
}
type ProvenanceSource string
type McpServiceOauth struct {
	Kind   string  `json:"kind"`
	Scopes *string `json:"scopes,omitempty"`
}

func safeEntryID(s string) string {
	if len(s) > 64 {
		return s[:64] + "…"
	}
	return s
}
func (e McpServiceEntry) Validate() error {
	at := safeEntryID(e.Server)
	req := func(field, v string) error {
		if v == "" {
			return fmt.Errorf("catalog entry %s: %s must be a non-empty string", at, field)
		}
		return nil
	}
	for _, x := range []struct{ n, v string }{{"server", e.Server}, {"label", e.Label}, {"service", e.Service}} {
		if err := req(x.n, x.v); err != nil {
			return err
		}
	}
	if !serverIDValid(e.Server) {
		return fmt.Errorf("catalog entry %s: server id must match ^[a-z0-9][a-z0-9-]{0,63}$", at)
	}
	switch t := e.Transport.(type) {
	case McpServiceTransportHttp:
		if err := validateHTTPS(t.URL); err != nil {
			return fmt.Errorf("catalog entry %s: transport.url must be an absolute HTTPS URL without credentials or a fragment", at)
		}
		if e.URL != t.URL {
			return fmt.Errorf("catalog entry %s: url must equal transport.url", at)
		}
	case McpServiceTransportSse:
		if err := validateHTTPS(t.URL); err != nil {
			return fmt.Errorf("catalog entry %s: transport.url must be an absolute HTTPS URL without credentials or a fragment", at)
		}
		if e.URL != t.URL {
			return fmt.Errorf("catalog entry %s: url must equal transport.url", at)
		}
	case McpServiceTransportHttpTemplate:
		if err := req("transport.template", t.Template); err != nil {
			return err
		}
		if len(t.Variables) == 0 {
			return fmt.Errorf("catalog entry %s: http-template transports need at least one variable", at)
		}
		if e.URL != "" {
			return fmt.Errorf("catalog entry %s: url must be empty for http-template transports", at)
		}
	case McpServiceTransportStdio:
		if len(t.Servers) == 0 {
			return fmt.Errorf("catalog entry %s: stdio transports need at least one server", at)
		}
		if e.URL != "" {
			return fmt.Errorf("catalog entry %s: url must be empty for stdio transports", at)
		}
	default:
		return fmt.Errorf("catalog entry %s: invalid transport", at)
	}
	if e.Setup.Status == SetupRequiresSetup && (e.Setup.Reason == nil || *e.Setup.Reason == "") {
		return fmt.Errorf("catalog entry %s: requires-setup entries need a reason", at)
	}
	for i, a := range e.Aliases {
		if strings.ToLower(a) != a || a == e.Server || (i > 0 && e.Aliases[i-1] >= a) {
			return fmt.Errorf("catalog entry %s: aliases must be lowercase, sorted, and unique", at)
		}
	}
	if len(e.Provenance) == 0 {
		return fmt.Errorf("catalog entry %s: provenance must be a non-empty array", at)
	}
	return nil
}
func validateHTTPS(s string) error {
	u, e := url.Parse(s)
	if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return fmt.Errorf("invalid")
	}
	return nil
}
func serverIDValid(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || i > 0 && c == '-') {
			return false
		}
	}
	return true
}
func ParsePluginsCatalog(data []byte) (PluginsCatalog, error) {
	var out PluginsCatalog
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&out); err != nil {
		return out, fmt.Errorf("catalog is not a valid catalog document")
	}
	if out.Version != 1 && out.Version != 2 {
		return out, fmt.Errorf("catalog has unsupported version %d", out.Version)
	}
	for _, e := range out.Entries {
		if err := e.Validate(); err != nil {
			return out, fmt.Errorf("%v (rejected)", err)
		}
	}
	seen := map[string]bool{}
	for _, e := range out.Entries {
		if seen[e.Server] {
			return out, fmt.Errorf("catalog contains duplicate server id %s", safeEntryID(e.Server))
		}
		seen[e.Server] = true
	}
	sort.Slice(out.Entries, func(i, j int) bool { return out.Entries[i].Server < out.Entries[j].Server })
	return out, nil
}
