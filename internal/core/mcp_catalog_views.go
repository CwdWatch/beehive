package core

import (
	"fmt"
	"net/url"
	"strings"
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
	if c.Expires > 0 && c.Expires <= time.Now().UnixMilli() && (c.Refresh == nil || *c.Refresh == "") {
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
	words := strings.FieldsFunc(strings.ToLower(f.ID), func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') })
	filtered := words[:0]
	for _, w := range words {
		if !strings.Contains(strings.ToLower(s.ServiceID+" "+s.Label), w) && w != "mcp" {
			filtered = append(filtered, w)
		}
	}
	noun := f.Label
	if len(filtered) > 0 {
		noun = strings.Join(filtered, " ")
	}
	return s.Label + " " + noun
}
