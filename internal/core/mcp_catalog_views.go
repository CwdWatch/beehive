package core

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

func mcpCredentialKey(id string) string { return "mcp:" + id }
func McpCredentialKey(id string) string { return mcpCredentialKey(id) }

type OAuthGrantUsabilityReason string

const (
	OAuthMissing          OAuthGrantUsabilityReason = "missing"
	OAuthWrongType        OAuthGrantUsabilityReason = "wrong_type"
	OAuthEmptyAccess      OAuthGrantUsabilityReason = "empty_access"
	OAuthUnbound          OAuthGrantUsabilityReason = "unbound"
	OAuthCrossEndpoint    OAuthGrantUsabilityReason = "cross_endpoint"
	OAuthExpiredNoRefresh OAuthGrantUsabilityReason = "expired_no_refresh"
)

func concreteOAuthEndpoint(s string) bool {
	if strings.ContainsAny(s, "{}") {
		return false
	}
	u, e := url.Parse(s)
	if e != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))
}
func ConcreteOAuthEndpoint(s string) bool { return concreteOAuthEndpoint(s) }
func freshMcpLoginAllowed(s McpServiceDescriptor) bool {
	u := s.Transport.Endpoint()
	return u != nil && s.Transport.Kind == "http" && concreteOAuthEndpoint(*u) && (s.AuthStrategy == AuthStrategy("oauth") || s.AuthStrategy == AuthStrategy("unknown")) && s.Setup.Status == SetupStatus("ready") && !s.PinnedFromRecord
}
func oauthGrantUsable(c *AuthCredential, endpoint string) error {
	if c == nil {
		return fmt.Errorf("%s", OAuthMissing)
	}
	if c.Type != "oauth" {
		return fmt.Errorf("%s", OAuthWrongType)
	}
	if c.Access == "" {
		return fmt.Errorf("%s", OAuthEmptyAccess)
	}
	if c.Endpoint == nil {
		return fmt.Errorf("%s", OAuthUnbound)
	}
	if *c.Endpoint != endpoint {
		return fmt.Errorf("%s", OAuthCrossEndpoint)
	}
	if c.Expires <= time.Now().UnixMilli() && (c.Refresh == nil || *c.Refresh == "") {
		return fmt.Errorf("%s", OAuthExpiredNoRefresh)
	}
	return nil
}
func mcpCredentialFields(s McpServiceDescriptor) []McpSetupField {
	var r []McpSetupField
	for _, f := range s.Setup.Fields {
		if f.Required && f.Kind != nil && (*f.Kind == SetupFieldKind("bearer-token") || *f.Kind == SetupFieldKind("api-key")) {
			r = append(r, f)
		}
	}
	return r
}

type McpPasteCredential struct {
	Field    McpSetupField
	FieldIDs []string
}

func mcpPasteCredential(s McpServiceDescriptor) *McpPasteCredential {
	f := mcpCredentialFields(s)
	if len(f) == 0 {
		return nil
	}
	key := f[0].ID
	if f[0].CredentialSet != nil {
		key = *f[0].CredentialSet
	}
	ids := make([]string, 0, len(f))
	for _, x := range f {
		k := x.ID
		if x.CredentialSet != nil {
			k = *x.CredentialSet
		}
		if k != key {
			return nil
		}
		ids = append(ids, x.ID)
	}
	return &McpPasteCredential{Field: f[0], FieldIDs: ids}
}
func isPasteableTokenService(s McpServiceDescriptor) bool {
	return s.Transport.Endpoint() != nil && s.Setup.Status == SetupStatus("requires-setup") && mcpPasteCredential(s) != nil
}
func IsPasteableTokenService(s McpServiceDescriptor) bool { return isPasteableTokenService(s) }
func mcpCredentialFieldPromptLabel(s McpServiceDescriptor, f McpSetupField) string {
	acronyms := map[string]bool{"api": true, "aws": true, "ci": true, "sdk": true, "cli": true, "id": true}
	strip := map[string]bool{"mcp": true}
	for _, text := range []string{s.ServiceID, s.Label} {
		for _, word := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) }) {
			strip[word] = true
		}
	}
	tokens := strings.FieldsFunc(f.ID, func(r rune) bool { return r == '_' || r == '-' })
	kept := make([]string, 0, len(tokens))
	serviceID := strings.ToLower(s.ServiceID)
	for _, token := range tokens {
		lower := strings.ToLower(token)
		if token == "" || strip[lower] {
			continue
		}
		if len(kept) == 0 {
			if strings.HasPrefix(serviceID, lower) {
				continue
			}
			allUpper := true
			for _, r := range token {
				if r < 'A' || r > 'Z' {
					allUpper = false
					break
				}
			}
			if len(token) <= 3 && allUpper && !acronyms[lower] && strings.HasPrefix(serviceID, strings.ToLower(token[:1])) {
				continue
			}
		}
		if token == "PAT" {
			kept = append(kept, "personal access token")
		} else if acronyms[lower] {
			kept = append(kept, strings.ToUpper(token))
		} else {
			kept = append(kept, lower)
		}
	}
	noun := f.Label
	if len(kept) > 0 {
		noun = strings.ReplaceAll(strings.Join(kept, " "), "token token", "token")
	}
	return strings.TrimSpace(s.Label + " " + noun)
}

// ReservedOwnership describes whether a settings entry may own a legacy built-in id.
type ReservedOwnership struct {
	Kind string
	Hint string
}

func reservedMcpOwnership(service *McpServiceDescriptor, config *McpServerConfig) ReservedOwnership {
	canonical := ReservedOwnership{Kind: "canonical"}
	if service == nil || !service.LegacyBuiltin || config == nil {
		return canonical
	}
	conflict := ReservedOwnership{Kind: "conflict", Hint: "This name belongs to a built-in service. Rename or remove the conflicting server settings; saved accounts remain available for removal."}
	if config.Type != "http" {
		return conflict
	}
	if config.Enabled != nil && !*config.Enabled {
		return ReservedOwnership{Kind: "disabled"}
	}
	usesOAuth := config.OAuth != nil && *config.OAuth
	headersEmpty := len(config.Headers) == 0
	if service.Transport.Endpoint() != nil && *service.Transport.Endpoint() == config.URL && usesOAuth && config.BearerTokenEnvVar == nil && headersEmpty {
		return canonical
	}
	return conflict
}

// McpLoginEligibility is the resolved decision to start an OAuth login for one connection.
type McpLoginEligibility struct {
	Allowed   bool
	Endpoint  *string
	SetupHint *string
	Repair    bool
}

func mcpLoginEligibility(connectionID string, service *McpServiceDescriptor, userConfig, reservedConfig *McpServerConfig, record *McpConnectionRecord, credential *AuthCredential, addAccount, explicitLogin bool) McpLoginEligibility {
	deny := func(hint string) McpLoginEligibility { return McpLoginEligibility{SetupHint: strptr(hint)} }
	ownership := reservedMcpOwnership(service, reservedConfig)
	if ownership.Kind != "canonical" {
		if ownership.Kind == "disabled" {
			return deny("Disabled in settings.")
		}
		return deny(ownership.Hint)
	}
	if record != nil && record.AttemptID != nil {
		return deny("Login in progress. Finish it or remove the account to cancel.")
	}
	var config *McpServerConfig
	if service == nil || !service.LegacyBuiltin {
		config = userConfig
	}
	if config != nil && config.Enabled != nil && !*config.Enabled {
		return deny("Disabled in settings.")
	}
	if config != nil {
		if config.Type != "http" || config.BearerTokenEnvVar != nil || (!explicitLogin && (config.OAuth == nil || !*config.OAuth)) {
			return deny("This server uses settings-managed authentication. Manage it through /mcp or settings.")
		}
	}
	if config == nil && service != nil && service.AuthStrategy != AuthStrategy("oauth") && service.AuthStrategy != AuthStrategy("unknown") {
		if service.Setup.Reason != nil {
			return deny(*service.Setup.Reason)
		}
		return deny("This service does not use automatic OAuth login.")
	}
	if config == nil && service != nil && service.Setup.Status == SetupStatus("requires-setup") {
		if service.Setup.Reason != nil {
			return deny(*service.Setup.Reason)
		}
		return deny("This service requires setup before OAuth login.")
	}
	var boundEndpoint *string
	if credential != nil && credential.Type == "oauth" && credential.Access != "" && credential.Endpoint != nil && concreteOAuthEndpoint(*credential.Endpoint) {
		boundEndpoint = credential.Endpoint
	}
	var exactRecord *McpConnectionRecord
	if record != nil && record.ConnectionID == connectionID && (service == nil || service.ServiceID == record.ServiceID) {
		exactRecord = record
	}
	var verifiedEndpoint *string
	if exactRecord != nil && exactRecord.Status == McpConnectionConnected && exactRecord.VerifiedAt != nil && *exactRecord.VerifiedAt > 0 {
		verifiedEndpoint = &exactRecord.Endpoint
	}
	var repairEndpoint *string
	if exactRecord != nil {
		if boundEndpoint != nil && *boundEndpoint == exactRecord.Endpoint {
			repairEndpoint = boundEndpoint
		} else if verifiedEndpoint != nil && *verifiedEndpoint == exactRecord.Endpoint {
			repairEndpoint = verifiedEndpoint
		}
	} else {
		repairEndpoint = boundEndpoint
	}
	if addAccount && repairEndpoint != nil && concreteOAuthEndpoint(*repairEndpoint) {
		return McpLoginEligibility{Allowed: true, Endpoint: repairEndpoint, Repair: true}
	}
	if !addAccount && config == nil && repairEndpoint != nil && concreteOAuthEndpoint(*repairEndpoint) {
		return McpLoginEligibility{Allowed: true, Endpoint: repairEndpoint, Repair: true}
	}
	if config != nil && config.Type == "http" && concreteOAuthEndpoint(config.URL) {
		return McpLoginEligibility{Allowed: true, Endpoint: &config.URL}
	}
	if service != nil {
		if freshMcpLoginAllowed(*service) {
			return McpLoginEligibility{Allowed: true, Endpoint: service.Transport.Endpoint()}
		}
		if service.PinnedFromRecord {
			return deny("The catalog source is unavailable. Only an approved saved account endpoint can be repaired; remove this account or restore its source.")
		}
	}
	return deny("This service requires a concrete OAuth endpoint and supported setup before it can be connected.")
}

type McpStaticTokenUsabilityReason string

const (
	McpStaticTokenMissing       McpStaticTokenUsabilityReason = "missing"
	McpStaticTokenWrongType     McpStaticTokenUsabilityReason = "wrong_type"
	McpStaticTokenUnbound       McpStaticTokenUsabilityReason = "unbound"
	McpStaticTokenCrossEndpoint McpStaticTokenUsabilityReason = "cross_endpoint"
	McpStaticTokenEmptyBearer   McpStaticTokenUsabilityReason = "empty_bearer"
)

// mcpStaticTokenUsable validates a saved, pasted bearer token against its approved endpoint.
func mcpStaticTokenUsable(c *AuthCredential, endpoint string) error {
	if c == nil {
		return fmt.Errorf("%s", McpStaticTokenMissing)
	}
	if c.Type != "mcp_static_token" {
		return fmt.Errorf("%s", McpStaticTokenWrongType)
	}
	if c.Bearer == "" {
		return fmt.Errorf("%s", McpStaticTokenEmptyBearer)
	}
	if c.Endpoint == nil {
		return fmt.Errorf("%s", McpStaticTokenUnbound)
	}
	if *c.Endpoint != endpoint {
		return fmt.Errorf("%s", McpStaticTokenCrossEndpoint)
	}
	return nil
}
