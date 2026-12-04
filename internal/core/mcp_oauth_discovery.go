package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

const endpointLabel = "MCP endpoint"
const tokenExpiryBufferMS int64 = 5 * 60 * 1000

type AuthServerMetadata struct {
	Issuer                string
	AuthorizationEndpoint string
	TokenEndpoint         string
	RegistrationEndpoint  *string
	ScopesSupported       []string
}
type ProtectedResourceMetadata struct {
	Resource             string
	AuthorizationServers []string
	ScopesSupported      []string
}
type AudienceMode string

const (
	AudienceExact  AudienceMode = "exact"
	AudienceOrigin AudienceMode = "origin"
)

type OAuthDiscovery struct {
	Metadata          AuthServerMetadata
	ProtectedResource *ProtectedResourceMetadata
	Resource          *string
	Issuer            *string
	AudienceMode      *AudienceMode
}
type OAuthTokenResponse struct {
	AccessToken  string
	RefreshToken *string
	ExpiresIn    *int64
}

func validatedHTTPSURL(value, name string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil || !u.IsAbs() || u.Host == "" {
		return nil, fmt.Errorf("%s must be an absolute HTTPS URL", name)
	}
	if u.Scheme != "https" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("%s must be an absolute HTTPS URL without credentials or a fragment", name)
	}
	return u, nil
}
func canonicalResource(u *url.URL) string {
	s := origin(u)
	if (u.Path == "" || u.Path == "/") && u.RawQuery == "" {
		return s
	}
	s += u.EscapedPath()
	if u.RawQuery != "" {
		s += "?" + u.RawQuery
	}
	return s
}
func origin(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port != "" && !(u.Scheme == "https" && port == "443") {
		host = netJoinHostPort(host, port)
	}
	return strings.ToLower(u.Scheme) + "://" + host
}
func netJoinHostPort(host, port string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]:" + port
	}
	return host + ":" + port
}
func authServerMetadataURLs(issuer *url.URL) []string {
	if issuer.RawQuery != "" {
		return nil
	}
	path := strings.TrimRight(issuer.EscapedPath(), "/")
	return []string{origin(issuer) + "/.well-known/oauth-authorization-server" + path, origin(issuer) + path + "/.well-known/openid-configuration"}
}
func objectString(o map[string]any, key string) (string, bool) {
	s, ok := o[key].(string)
	return s, ok
}
func authorizationServerMetadata(v any, issuer string, exact bool) (AuthServerMetadata, error) {
	o, ok := v.(map[string]any)
	if !ok {
		return AuthServerMetadata{}, fmt.Errorf("Authorization server metadata for %s is invalid", issuer)
	}
	mi, ok := objectString(o, "issuer")
	if !ok {
		return AuthServerMetadata{}, fmt.Errorf("Authorization server metadata for %s is missing its issuer", issuer)
	}
	if exact {
		trim := func(s string) string { return strings.TrimSuffix(s, "/") }
		if trim(mi) != trim(issuer) {
			return AuthServerMetadata{}, fmt.Errorf("Authorization server metadata issuer does not exactly match %s", issuer)
		}
	} else {
		a, e := validatedHTTPSURL(mi, "Authorization server metadata issuer")
		if e != nil {
			return AuthServerMetadata{}, e
		}
		b, e := validatedHTTPSURL(issuer, "Authorization server issuer")
		if e != nil {
			return AuthServerMetadata{}, e
		}
		if origin(a) != origin(b) || a.RawQuery != "" {
			return AuthServerMetadata{}, fmt.Errorf("Origin authorization server metadata issuer must stay on %s", origin(b))
		}
	}
	auth, ok1 := objectString(o, "authorization_endpoint")
	token, ok2 := objectString(o, "token_endpoint")
	if !ok1 || !ok2 {
		return AuthServerMetadata{}, fmt.Errorf("Authorization server metadata for %s is missing required endpoints", issuer)
	}
	if _, e := validatedHTTPSURL(auth, "Authorization endpoint"); e != nil {
		return AuthServerMetadata{}, e
	}
	if _, e := validatedHTTPSURL(token, "Token endpoint"); e != nil {
		return AuthServerMetadata{}, e
	}
	m := AuthServerMetadata{Issuer: mi, AuthorizationEndpoint: auth, TokenEndpoint: token}
	if x, has := o["registration_endpoint"]; has {
		s, _ := x.(string)
		if _, e := validatedHTTPSURL(s, "Registration endpoint"); e != nil {
			return m, e
		}
		m.RegistrationEndpoint = &s
	}
	m.ScopesSupported = oauthStringArray(o["scopes_supported"])
	return m, nil
}
func oauthStringArray(v any) []string {
	a, ok := v.([]any)
	if !ok {
		return nil
	}
	out := []string{}
	for _, x := range a {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
func jsonMetadata(r OAuthHttpResponse, u string) (any, error) {
	if r.Status != 200 {
		return nil, fmt.Errorf("GET %s failed: %d", u, r.Status)
	}
	ct := r.ContentType()
	if ct == nil || *ct != "application/json" {
		return nil, fmt.Errorf("GET %s did not return application/json", u)
	}
	var v any
	if json.Unmarshal([]byte(r.Body), &v) != nil {
		return nil, fmt.Errorf("GET %s did not return application/json", u)
	}
	return v, nil
}
func discoverAuthorizationServer(ctx context.Context, http OAuthHttp, issuer string, exact bool) (AuthServerMetadata, error) {
	u, e := validatedHTTPSURL(issuer, "Authorization server issuer")
	if e != nil {
		return AuthServerMetadata{}, e
	}
	if u.RawQuery != "" {
		return AuthServerMetadata{}, fmt.Errorf("Authorization server issuer must not contain a query string")
	}
	candidates := authServerMetadataURLs(u)
	last := ""
	for _, candidate := range candidates {
		r, err := http.Request(ctx, OAuthHttpRequest{Method: OAuthHttpGet, URL: candidate})
		if err != nil {
			last = err.Error()
			continue
		}
		if r.Status == 404 {
			continue
		}
		v, err := jsonMetadata(r, candidate)
		if err == nil {
			var m AuthServerMetadata
			m, err = authorizationServerMetadata(v, issuer, exact)
			if err == nil {
				return m, nil
			}
		}
		last = err.Error()
	}
	return AuthServerMetadata{}, fmt.Errorf("Could not discover OAuth metadata for %s. Tried %s. Last error: %s", issuer, strings.Join(candidates, ", "), last)
}
func resourceAudienceMode(endpoint *url.URL, declared string) (AudienceMode, error) {
	r, e := validatedHTTPSURL(declared, "Protected-resource resource")
	if e != nil {
		return "", e
	}
	if origin(r) == origin(endpoint) && r.EscapedPath() == endpoint.EscapedPath() && r.RawQuery == endpoint.RawQuery {
		return AudienceExact, nil
	}
	if origin(r) == origin(endpoint) && (r.Path == "/" || r.Path == "") && r.RawQuery == "" {
		return AudienceOrigin, nil
	}
	return "", fmt.Errorf("Protected-resource metadata resource does not match the configured endpoint %s or its origin", canonicalResource(endpoint))
}
func resourceMetadata(v any, endpoint *url.URL) (ProtectedResourceMetadata, error) {
	o, ok := v.(map[string]any)
	if !ok {
		return ProtectedResourceMetadata{}, errors.New("Protected-resource metadata is invalid")
	}
	r, ok := objectString(o, "resource")
	if !ok {
		return ProtectedResourceMetadata{}, errors.New("Protected-resource metadata is invalid")
	}
	arr, ok := o["authorization_servers"].([]any)
	if !ok || len(arr) == 0 {
		return ProtectedResourceMetadata{}, errors.New("Protected-resource metadata has no authorization_servers")
	}
	m := ProtectedResourceMetadata{Resource: r, ScopesSupported: oauthStringArray(o["scopes_supported"])}
	for _, x := range arr {
		s, ok := x.(string)
		if !ok {
			return m, errors.New("Protected-resource metadata has an invalid authorization server")
		}
		if _, e := validatedHTTPSURL(s, "Authorization server issuer"); e != nil {
			return m, e
		}
		m.AuthorizationServers = append(m.AuthorizationServers, s)
	}
	if _, e := resourceAudienceMode(endpoint, r); e != nil {
		return m, e
	}
	return m, nil
}
func resourceMetadataURL(u *url.URL) string {
	path := u.EscapedPath()
	if path == "/" {
		path = ""
	}
	s := origin(u) + "/.well-known/oauth-protected-resource" + path
	if u.RawQuery != "" {
		s += "?" + u.RawQuery
	}
	return s
}
func headerResourceMetadata(value *string) *string {
	if value == nil {
		return nil
	}
	low := strings.ToLower(*value)
	i := strings.Index(low, "resource_metadata")
	if i < 0 {
		return nil
	}
	tail := strings.TrimSpace((*value)[i+len("resource_metadata"):])
	if !strings.HasPrefix(tail, "=") {
		return nil
	}
	tail = strings.TrimSpace(tail[1:])
	if len(tail) < 2 || tail[0] != '"' {
		return nil
	}
	var b strings.Builder
	escaped := false
	for _, r := range tail[1:] {
		if escaped {
			b.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		if r == '"' {
			s := b.String()
			return &s
		}
		b.WriteRune(r)
	}
	return nil
}
func discover(ctx context.Context, http OAuthHttp, endpoint string) (OAuthDiscovery, error) {
	u, e := validatedHTTPSURL(endpoint, endpointLabel)
	if e != nil {
		return OAuthDiscovery{}, e
	}
	probe, err := http.Request(ctx, OAuthHttpRequest{Method: OAuthHttpGet, URL: endpoint})
	var ptr *string
	if err == nil {
		ptr = headerResourceMetadata(probe.Header("www-authenticate"))
	}
	candidate := resourceMetadataURL(u)
	if ptr != nil {
		if _, e := validatedHTTPSURL(*ptr, "resource_metadata"); e != nil {
			return OAuthDiscovery{}, e
		}
		candidate = *ptr
	}
	r, e := http.Request(ctx, OAuthHttpRequest{Method: OAuthHttpGet, URL: candidate})
	if e != nil {
		return OAuthDiscovery{}, e
	}
	if r.Status == 404 && ptr == nil {
		m, e := discoverAuthorizationServer(ctx, http, origin(u), false)
		if e != nil {
			return OAuthDiscovery{}, e
		}
		return OAuthDiscovery{Metadata: m}, nil
	}
	v, e := jsonMetadata(r, candidate)
	if e != nil {
		return OAuthDiscovery{}, e
	}
	pr, e := resourceMetadata(v, u)
	if e != nil {
		return OAuthDiscovery{}, e
	}
	issuer := pr.AuthorizationServers[0]
	mode, e := resourceAudienceMode(u, pr.Resource)
	if e != nil {
		return OAuthDiscovery{}, e
	}
	m, e := discoverAuthorizationServer(ctx, http, issuer, true)
	if e != nil {
		return OAuthDiscovery{}, e
	}
	return OAuthDiscovery{Metadata: m, ProtectedResource: &pr, Resource: &pr.Resource, Issuer: &issuer, AudienceMode: &mode}, nil
}
func redirectURIs(callbackPort *uint16) ([]string, error) {
	ports := []uint16{}
	if callbackPort != nil {
		if *callbackPort == 0 {
			return nil, errors.New("OAuth callbackPort must be between 1 and 65535")
		}
		ports = append(ports, *callbackPort)
	} else {
		for p := uint16(53700); p < 53710; p++ {
			ports = append(ports, p)
		}
	}
	out := make([]string, 0, len(ports))
	for _, p := range ports {
		out = append(out, fmt.Sprintf("http://localhost:%d/callback", p))
	}
	return out, nil
}
func registerOAuthClient(ctx context.Context, http OAuthHttp, registrationEndpoint, label string, scope *string, callbackPort *uint16) (string, error) {
	if _, e := validatedHTTPSURL(registrationEndpoint, "Registration endpoint"); e != nil {
		return "", e
	}
	redirects, e := redirectURIs(callbackPort)
	if e != nil {
		return "", e
	}
	body := map[string]any{"client_name": "Beehive (" + label + ")", "redirect_uris": redirects, "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}, "token_endpoint_auth_method": "none"}
	if scope != nil && *scope != "" {
		body["scope"] = *scope
	}
	b, _ := json.Marshal(body)
	bs := string(b)
	r, e := http.Request(ctx, OAuthHttpRequest{Method: OAuthHttpPost, URL: registrationEndpoint, Headers: [][2]string{{"Content-Type", "application/json"}}, Body: &bs})
	if e != nil {
		return "", e
	}
	if r.Status < 200 || r.Status >= 300 {
		return "", fmt.Errorf("POST %s failed: %d", registrationEndpoint, r.Status)
	}
	var v map[string]any
	if json.Unmarshal([]byte(r.Body), &v) != nil {
		return "", fmt.Errorf("POST %s returned invalid JSON", registrationEndpoint)
	}
	id, ok := objectString(v, "client_id")
	if !ok || id == "" {
		return "", fmt.Errorf("Dynamic client registration at %s returned no client_id", registrationEndpoint)
	}
	return id, nil
}
func exchangeOAuthToken(ctx context.Context, http OAuthHttp, tokenEndpoint string, params [][2]string) (OAuthTokenResponse, error) {
	if _, e := validatedHTTPSURL(tokenEndpoint, "Token endpoint"); e != nil {
		return OAuthTokenResponse{}, e
	}
	values := url.Values{}
	for _, p := range params {
		values.Add(p[0], p[1])
	}
	body := values.Encode()
	r, e := http.Request(ctx, OAuthHttpRequest{Method: OAuthHttpPost, URL: tokenEndpoint, Headers: [][2]string{{"Content-Type", "application/x-www-form-urlencoded"}}, Body: &body})
	if e != nil {
		return OAuthTokenResponse{}, e
	}
	if r.Status < 200 || r.Status >= 300 {
		return OAuthTokenResponse{}, fmt.Errorf("Token request to %s failed: %d", tokenEndpoint, r.Status)
	}
	var v map[string]any
	if json.Unmarshal([]byte(r.Body), &v) != nil {
		return OAuthTokenResponse{}, fmt.Errorf("Token request to %s returned invalid JSON", tokenEndpoint)
	}
	a, ok := objectString(v, "access_token")
	if !ok || a == "" {
		return OAuthTokenResponse{}, fmt.Errorf("Token request to %s returned no access_token", tokenEndpoint)
	}
	t := OAuthTokenResponse{AccessToken: a}
	if raw, ok := v["refresh_token"]; ok {
		val, ok := raw.(string)
		if !ok {
			return t, fmt.Errorf("Token request to %s returned an invalid refresh_token", tokenEndpoint)
		}
		t.RefreshToken = &val
	}
	if raw, ok := v["expires_in"]; ok {
		switch x := raw.(type) {
		case float64:
			if x < -9.22e18 || x >= 9.22e18 || x != float64(int64(x)) {
				return t, fmt.Errorf("Token request to %s returned an invalid expires_in", tokenEndpoint)
			}
			sec := int64(x)
			t.ExpiresIn = &sec
		default:
			return t, fmt.Errorf("Token request to %s returned an invalid expires_in", tokenEndpoint)
		}
	}
	return t, nil
}
func base64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, e := rand.Read(b); e != nil {
		panic("system entropy is unavailable")
	}
	return b
}
func generatePKCE() (string, string) {
	v := base64url(randomBytes(32))
	h := sha256.Sum256([]byte(v))
	return v, base64url(h[:])
}
func randomOAuthState() string { return base64url(randomBytes(32)) }
func parseRedirectInput(input, expected string) (string, string, error) {
	v := strings.TrimSpace(input)
	var code, state string
	if u, e := url.Parse(v); e == nil && u.IsAbs() {
		code = u.Query().Get("code")
		state = u.Query().Get("state")
	} else if strings.Contains(v, "=") {
		q, e := url.ParseQuery(v)
		if e == nil {
			code = q.Get("code")
			state = q.Get("state")
		}
	} else {
		code = v
	}
	if state != "" && state != expected {
		return "", "", errors.New("OAuth state mismatch")
	}
	if code == "" {
		return "", "", errors.New("Missing authorization code")
	}
	if state == "" {
		state = expected
	}
	return code, state, nil
}
