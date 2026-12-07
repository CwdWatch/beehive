package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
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

func (counts *CatalogCounts) UnmarshalJSON(data []byte) error {
	type canonical CatalogCounts
	var value struct {
		canonical
		ReadinessPrimeRestricted *uint64 `json:"readinessPrimeRestricted"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	_, legacy := fields["readinessPrimeRestricted"]
	_, current := fields["readinessBeehiveRestricted"]
	if legacy && current {
		return fmt.Errorf("duplicate readiness count")
	}
	*counts = CatalogCounts(value.canonical)
	if counts.ReadinessBeehiveRestricted == nil {
		counts.ReadinessBeehiveRestricted = value.ReadinessPrimeRestricted
	}
	return nil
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

func (e *McpServiceEntry) UnmarshalJSON(data []byte) error {
	type entry McpServiceEntry
	var value struct {
		entry
		URL           *string    `json:"url"`
		Aliases       *[]*string `json:"aliases"`
		LegacyBuiltin *bool      `json:"legacyBuiltin"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	if value.LegacyBuiltin == nil {
		return fmt.Errorf("legacyBuiltin must be a boolean")
	}
	if value.URL == nil {
		return fmt.Errorf("url must be a string")
	}
	*e = McpServiceEntry(value.entry)
	e.URL = *value.URL
	e.LegacyBuiltin = *value.LegacyBuiltin
	if value.Aliases != nil {
		e.Aliases = make([]string, 0, len(*value.Aliases))
		for _, alias := range *value.Aliases {
			if alias == nil {
				return fmt.Errorf("aliases must contain strings")
			}
			e.Aliases = append(e.Aliases, *alias)
		}
	}
	return nil
}

type McpServiceTransport struct {
	Type      string             `json:"type"`
	URL       string             `json:"url,omitempty"`
	Template  string             `json:"template,omitempty"`
	Variables []TemplateVariable `json:"variables,omitempty"`
	Servers   []StdioServerDef   `json:"servers,omitempty"`
}

func (t *McpServiceTransport) UnmarshalJSON(data []byte) error {
	var tag struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &tag); err != nil {
		return err
	}
	decode := func(dst any) error {
		d := json.NewDecoder(bytes.NewReader(data))
		d.DisallowUnknownFields()
		return d.Decode(dst)
	}
	var result McpServiceTransport
	result.Type = tag.Type
	switch tag.Type {
	case "http", "sse":
		var v struct {
			Type string  `json:"type"`
			URL  *string `json:"url"`
		}
		if err := decode(&v); err != nil {
			return err
		}
		if v.URL == nil {
			return fmt.Errorf("transport url is required")
		}
		result.URL = *v.URL
	case "http-template":
		var v struct {
			Type      string              `json:"type"`
			Template  *string             `json:"template"`
			Variables *[]TemplateVariable `json:"variables"`
		}
		if err := decode(&v); err != nil {
			return err
		}
		if v.Template == nil || v.Variables == nil {
			return fmt.Errorf("transport template and variables are required")
		}
		result.Template, result.Variables = *v.Template, *v.Variables
	case "stdio":
		var v struct {
			Type    string            `json:"type"`
			Servers *[]StdioServerDef `json:"servers"`
		}
		if err := decode(&v); err != nil {
			return err
		}
		if v.Servers == nil {
			return fmt.Errorf("transport servers are required")
		}
		result.Servers = *v.Servers
	default:
		return fmt.Errorf("invalid transport type")
	}
	*t = result
	return nil
}

func (t McpServiceTransport) Endpoint() *string {
	if t.Type == "http" || t.Type == "sse" {
		return &t.URL
	}
	return nil
}

type TemplateVariable struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (v *TemplateVariable) UnmarshalJSON(data []byte) error {
	var value struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&value); err != nil {
		return err
	}
	if value.Name == nil || value.Description == nil {
		return fmt.Errorf("template variable name and description are required")
	}
	*v = TemplateVariable{Name: *value.Name, Description: *value.Description}
	return nil
}

type StdioServerDef struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

func (s *StdioServerDef) UnmarshalJSON(data []byte) error {
	var value struct {
		Name    *string            `json:"name"`
		Command *string            `json:"command"`
		Args    []*string          `json:"args"`
		Env     map[string]*string `json:"env"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&value); err != nil {
		return err
	}
	if value.Name == nil || value.Command == nil {
		return fmt.Errorf("stdio server name and command are required")
	}
	result := StdioServerDef{Name: *value.Name, Command: *value.Command}
	if value.Args != nil {
		result.Args = make([]string, 0, len(value.Args))
		for _, arg := range value.Args {
			if arg == nil {
				return fmt.Errorf("stdio server args must contain strings")
			}
			result.Args = append(result.Args, *arg)
		}
	}
	if value.Env != nil {
		result.Env = make(map[string]string, len(value.Env))
		for key, val := range value.Env {
			if val == nil {
				return fmt.Errorf("stdio server env values must be strings")
			}
			result.Env[key] = *val
		}
	}
	*s = result
	return nil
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

func (s *McpServiceSetup) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		return fmt.Errorf("setup must be an object")
	}
	seen := make(map[string]bool)
	for decoder.More() {
		token, err = decoder.Token()
		if err != nil {
			return err
		}
		key := token.(string)
		switch key {
		case "status", "reason", "fields", "readiness", "requirement":
		default:
			return fmt.Errorf("unknown setup field %q", key)
		}
		if seen[key] {
			return fmt.Errorf("duplicate setup field %q", key)
		}
		seen[key] = true
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
	}
	type setup McpServiceSetup
	var value setup
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value.Status != SetupReady && value.Status != SetupRequiresSetup {
		return fmt.Errorf("invalid or missing setup status %q", value.Status)
	}
	*s = McpServiceSetup(value)
	return nil
}

type SetupStatus string

const (
	SetupReady         SetupStatus = "ready"
	SetupRequiresSetup SetupStatus = "requires-setup"
)

type Readiness string

func (r *Readiness) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value == "prime-restricted" {
		value = string(ReadinessBeehiveRestricted)
	}
	switch Readiness(value) {
	case ReadinessOAuthReady, ReadinessUserSetup, ReadinessBeehiveRestricted, ReadinessUnknown:
	default:
		return fmt.Errorf("invalid readiness %q", value)
	}
	*r = Readiness(value)
	return nil
}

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

func (f *McpSetupField) UnmarshalJSON(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	token, err := d.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		return fmt.Errorf("setup field must be an object")
	}
	seen := make(map[string]bool)
	for d.More() {
		token, err = d.Token()
		if err != nil {
			return err
		}
		key := token.(string)
		switch key {
		case "id", "label", "description", "required", "kind", "credentialSet":
		default:
			return fmt.Errorf("unknown setup field property %q", key)
		}
		if seen[key] {
			return fmt.Errorf("duplicate setup field property %q", key)
		}
		seen[key] = true
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return err
		}
	}
	type field McpSetupField
	var value struct {
		field
		Required *bool `json:"required"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	if value.Required == nil {
		return fmt.Errorf("required must be a boolean")
	}
	*f = McpSetupField(value.field)
	f.Required = *value.Required
	return nil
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

func (s *ProvenanceSource) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	if value == "prime" {
		value = "beehive"
	}
	*s = ProvenanceSource(value)
	return nil
}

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

func requireCatalogString(entryID, field, value string) error {
	if value == "" {
		return fmt.Errorf("catalog entry %s: %s must be a non-empty string", safeEntryID(entryID), field)
	}
	return nil
}

func (e McpServiceEntry) Validate() error {
	at := safeEntryID(e.Server)
	if err := requireCatalogString(at, "server", e.Server); err != nil {
		return err
	}
	if !serverIDValid(e.Server) {
		return fmt.Errorf("catalog entry %s: server id must match ^[a-z0-9][a-z0-9-]{0,63}$", at)
	}
	if err := requireCatalogString(at, "label", e.Label); err != nil {
		return err
	}
	if err := requireCatalogString(at, "service", e.Service); err != nil {
		return err
	}
	if e.Aliases == nil {
		return fmt.Errorf("catalog entry %s: aliases must be an array", at)
	}
	if e.Auth.Strategy != AuthOauth && e.Auth.Strategy != AuthAPIKey && e.Auth.Strategy != AuthNone && e.Auth.Strategy != AuthUnknown {
		return fmt.Errorf("catalog entry %s: invalid auth strategy", at)
	}
	if e.Auth.ClientRegistration != ClientRegistrationDynamic && e.Auth.ClientRegistration != ClientRegistrationPreRegistered && e.Auth.ClientRegistration != ClientRegistrationUnknown {
		return fmt.Errorf("catalog entry %s: invalid client registration", at)
	}
	for _, scope := range e.Auth.ReviewedScopes {
		if err := requireCatalogString(at, "auth.reviewedScopes[]", scope); err != nil {
			return err
		}
	}
	switch e.Transport.Type {
	case "http", "sse":
		if err := validateHTTPS(e.Transport.URL); err != nil {
			return fmt.Errorf("catalog entry %s: transport.url must be an absolute HTTPS URL without credentials or a fragment", at)
		}
		if e.URL != e.Transport.URL {
			return fmt.Errorf("catalog entry %s: url must equal transport.url", at)
		}
	case "http-template":
		if err := requireCatalogString(at, "transport.template", e.Transport.Template); err != nil {
			return err
		}
		if len(e.Transport.Variables) == 0 {
			return fmt.Errorf("catalog entry %s: http-template transports need at least one variable", at)
		}
		for _, v := range e.Transport.Variables {
			if err := requireCatalogString(at, "transport.variables[].name", v.Name); err != nil {
				return err
			}
			if err := requireCatalogString(at, "transport.variables[].description", v.Description); err != nil {
				return err
			}
		}
		if e.URL != "" {
			return fmt.Errorf("catalog entry %s: url must be empty for http-template transports", at)
		}
	case "stdio":
		if len(e.Transport.Servers) == 0 {
			return fmt.Errorf("catalog entry %s: stdio transports need at least one server", at)
		}
		for _, server := range e.Transport.Servers {
			if err := requireCatalogString(at, "transport.servers[].name", server.Name); err != nil {
				return err
			}
			if err := requireCatalogString(at, "transport.servers[].command", server.Command); err != nil {
				return err
			}
		}
		if e.URL != "" {
			return fmt.Errorf("catalog entry %s: url must be empty for stdio transports", at)
		}
	default:
		return fmt.Errorf("catalog entry %s: invalid transport", at)
	}
	if e.Setup.Status != SetupReady && e.Setup.Status != SetupRequiresSetup {
		return fmt.Errorf("catalog entry %s: invalid setup status", at)
	}
	if e.Setup.Status == SetupRequiresSetup && (e.Setup.Reason == nil || *e.Setup.Reason == "") {
		return fmt.Errorf("catalog entry %s: requires-setup entries need a reason", at)
	}
	if e.Setup.Readiness != nil && *e.Setup.Readiness != ReadinessOAuthReady && *e.Setup.Readiness != ReadinessUserSetup && *e.Setup.Readiness != ReadinessBeehiveRestricted && *e.Setup.Readiness != ReadinessUnknown {
		return fmt.Errorf("catalog entry %s: invalid setup readiness", at)
	}
	if e.Setup.Requirement != nil && !validSetupRequirement(*e.Setup.Requirement) {
		return fmt.Errorf("catalog entry %s: invalid setup requirement", at)
	}
	for _, field := range e.Setup.Fields {
		if err := requireCatalogString(at, "setup.fields[].id", field.ID); err != nil {
			return err
		}
		if err := requireCatalogString(at, "setup.fields[].label", field.Label); err != nil {
			return err
		}
		if field.CredentialSet != nil {
			if err := requireCatalogString(at, "setup.fields[].credentialSet", *field.CredentialSet); err != nil {
				return err
			}
		}
		if field.Kind != nil && !validSetupFieldKind(*field.Kind) {
			return fmt.Errorf("catalog entry %s: invalid setup field kind", at)
		}
	}
	if e.OAuth != nil {
		if e.Auth.Strategy != AuthOauth {
			return fmt.Errorf("catalog entry %s: oauth is only allowed on oauth-strategy entries", at)
		}
		if e.OAuth.Kind != "oauth" {
			return fmt.Errorf("catalog entry %s: invalid oauth kind", at)
		}
		if e.OAuth.Scopes != nil {
			if err := requireCatalogString(at, "oauth.scopes", *e.OAuth.Scopes); err != nil {
				return err
			}
		}
	}
	if e.Verification.Status != VerificationMetadataReviewed && e.Verification.Status != VerificationUnverified {
		return fmt.Errorf("catalog entry %s: invalid verification status", at)
	}
	if len(e.Provenance) == 0 {
		return fmt.Errorf("catalog entry %s: provenance must be a non-empty array", at)
	}
	for _, p := range e.Provenance {
		if !validProvenanceSource(p.Source) {
			return fmt.Errorf("catalog entry %s: invalid provenance source", at)
		}
	}
	for i, alias := range e.Aliases {
		if strings.ToLower(alias) != alias || alias == e.Server {
			return fmt.Errorf("catalog entry %s: aliases must be lowercase strings distinct from the server id", at)
		}
		if i > 0 && e.Aliases[i-1] >= alias {
			return fmt.Errorf("catalog entry %s: aliases must be sorted and unique", at)
		}
	}
	return nil
}

func validSetupRequirement(v SetupRequirement) bool {
	switch v {
	case "api-key", "bearer-token", "registered-client", "tenant", "unsupported-transport", "local-runtime":
		return true
	default:
		return false
	}
}
func validSetupFieldKind(v SetupFieldKind) bool {
	switch v {
	case "env-var", "url", "client-id", "client-secret", "bearer-token", "api-key":
		return true
	default:
		return false
	}
}
func validProvenanceSource(v ProvenanceSource) bool {
	switch v {
	case "openai-plugins", "claude-plugins-official", "beehive", "user":
		return true
	default:
		return false
	}
}
func validateHTTPS(s string) error {
	if s == "" {
		return fmt.Errorf("invalid")
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || IsLiteralPrivateOrLoopbackHost(u.Hostname()) {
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
	var envelope struct {
		Version uint8              `json:"version"`
		Counts  *CatalogCounts     `json:"counts"`
		Entries *[]McpServiceEntry `json:"entries"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&envelope); err != nil || envelope.Counts == nil || envelope.Entries == nil {
		return out, fmt.Errorf("catalog is not a valid catalog document")
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return out, fmt.Errorf("catalog is not a valid catalog document")
	}
	out = PluginsCatalog{Version: envelope.Version, Counts: *envelope.Counts, Entries: *envelope.Entries}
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

// CompiledBuiltinServices returns the integrations that remain available when the live catalog is absent.
func CompiledBuiltinServices() []McpServiceEntry {
	entry := func(server, label, endpoint string, legacy bool, description, category, publisher, homepage, docs, privacy, support string, aliases []string, registration ClientRegistration) McpServiceEntry {
		optional := func(value string) *string {
			if value == "" {
				return nil
			}
			return &value
		}
		readiness := ReadinessOAuthReady
		return McpServiceEntry{
			Server: server, Service: server, Label: label, URL: endpoint,
			Description: optional(description), Category: optional(category), Publisher: optional(publisher), Homepage: optional(homepage), DocsURL: optional(docs), PrivacyURL: optional(privacy), SupportURL: optional(support),
			Aliases: aliases, Transport: McpServiceTransport{Type: "http", URL: endpoint},
			Auth:         McpServiceAuth{Strategy: AuthOauth, ClientRegistration: registration},
			Setup:        McpServiceSetup{Status: SetupReady, Readiness: &readiness},
			Verification: McpServiceVerification{Status: VerificationMetadataReviewed}, LegacyBuiltin: legacy,
			Provenance: []McpServiceProvenance{{Source: ProvenanceSource("beehive")}}, OAuth: &McpServiceOauth{Kind: "oauth"},
		}
	}
	return []McpServiceEntry{
		entry("linear", "Linear", "https://mcp.linear.app/mcp", true, "Search, create and update Linear issues, projects, and initiatives. Draft PRDs, write updates, analyze customer requests, and keep plans up to date — all from within ChatGPT", "Productivity", "Linear", "https://linear.app/", "", "https://linear.app/privacy", "https://linear.app/contact", []string{"linear-app"}, ClientRegistrationDynamic),
		entry("notion", "Notion", "https://mcp.notion.com/mcp", true, "Notion workflows for implementation planning, research synthesis, meeting preparation, and knowledge capture.", "Productivity", "Notion", "https://www.notion.so/", "", "https://www.notion.com/help/privacy", "", []string{"notion-workspace"}, ClientRegistrationDynamic),
		entry("slack", "Slack", "https://mcp.slack.com/mcp", false, "Search Slack, read channels and threads, and work with messages, files, and canvases.", "Productivity", "Slack", "https://slack.com/", "https://docs.slack.dev/ai/slack-mcp-server/connect-to-harnesses/", "", "", []string{}, ClientRegistrationPreRegistered),
	}
}
