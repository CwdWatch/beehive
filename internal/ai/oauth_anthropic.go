package ai

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"time"
)

const AnthropicClientID = "9d1c250a-e61b-44d9-88ed-5944d1962f5e"
const anthropicAuthorizeURL = "https://claude.ai/oauth/authorize"
const anthropicTokenURL = "https://platform.claude.com/v1/oauth/token"
const anthropicScopes = "org:create_api_key user:profile user:inference user:sessions:claude_code user:mcp_servers user:file_upload"
const DefaultTokenTimeoutMS uint64 = 30000
const RefreshTimeoutMS uint64 = 8000
const anthropicExpirySkewMS int64 = 300000
const LoginCancelled = "Login cancelled"

type AnthropicCredentials struct {
	Access  string `json:"access"`
	Refresh string `json:"refresh"`
	Expires int64  `json:"expires"`
}
type OAuthPrompt struct {
	Message     string
	Placeholder *string
	AllowEmpty  bool
}
type OAuthLoginUi interface {
	OnAuth(url string, instructions *string)
	OnProgress(message string)
	IsCancelled() bool
	ManualCodeInput() <-chan *string
	Prompt(OAuthPrompt) <-chan *string
}
type oauthCallbackCode struct{ Code, State string }
type anthropicToken struct {
	Access    string  `json:"access_token"`
	Refresh   string  `json:"refresh_token"`
	ExpiresIn float64 `json:"expires_in"`
}

func generateAnthropicPKCE() (string, string, error) {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		return "", "", e
	}
	v := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(v))
	return v, base64.RawURLEncoding.EncodeToString(sum[:]), nil
}
func AnthropicAuthorizationURL(challenge, verifier string) string {
	u, _ := url.Parse(anthropicAuthorizeURL)
	q := u.Query()
	for k, v := range map[string]string{"code": "true", "client_id": AnthropicClientID, "response_type": "code", "redirect_uri": AnthropicRedirectURI, "scope": anthropicScopes, "code_challenge": challenge, "code_challenge_method": "S256", "state": verifier} {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String()
}
func parseAnthropicPaste(input, verifier string) (*oauthCallbackCode, error) {
	code, state := ParseAuthorizationInput(input)
	if state != nil && *state != verifier {
		return nil, fmt.Errorf("OAuth state mismatch")
	}
	if code == nil {
		return nil, nil
	}
	st := verifier
	if state != nil {
		st = *state
	}
	return &oauthCallbackCode{*code, st}, nil
}
func LoginAnthropic(ctx context.Context, client *http.Client, ui OAuthLoginUi) (AnthropicCredentials, error) {
	if ui.IsCancelled() {
		return AnthropicCredentials{}, fmt.Errorf(LoginCancelled)
	}
	verifier, challenge, err := generateAnthropicPKCE()
	if err != nil {
		return AnthropicCredentials{}, err
	}
	server, err := StartAnthropicCallbackServer(verifier)
	if err != nil {
		return AnthropicCredentials{}, err
	}
	defer server.Close()
	instructions := "Complete login in your browser. If the browser is on another machine, paste the final redirect URL here."
	ui.OnAuth(AnthropicAuthorizationURL(challenge, verifier), &instructions)
	code, err := waitAnthropicCode(ctx, server, ui, verifier)
	if err != nil {
		return AnthropicCredentials{}, err
	}
	if ui.IsCancelled() {
		return AnthropicCredentials{}, fmt.Errorf(LoginCancelled)
	}
	ui.OnProgress("Exchanging authorization code for tokens...")
	body := map[string]any{"grant_type": "authorization_code", "client_id": AnthropicClientID, "code": code.Code, "state": code.State, "redirect_uri": AnthropicRedirectURI, "code_verifier": verifier}
	return requestAnthropicToken(ctx, client, body, "Token exchange", DefaultTokenTimeoutMS, " redirect_uri="+AnthropicRedirectURI+"; response_type=authorization_code;")
}
func waitAnthropicCode(ctx context.Context, server *AnthropicCallbackServer, ui OAuthLoginUi, verifier string) (*oauthCallbackCode, error) {
	cbctx, cancel := context.WithCancel(ctx)
	defer cancel()
	callback := make(chan *CallbackCode, 1)
	go func() { c, _ := server.WaitForCode(cbctx); callback <- c }()
	manual := ui.ManualCodeInput()
	for {
		if ui.IsCancelled() {
			return nil, fmt.Errorf(LoginCancelled)
		}
		select {
		case c := <-callback:
			if c != nil {
				return &oauthCallbackCode{c.Code, c.State}, nil
			}
		case answer, ok := <-manual:
			if !ok || answer == nil {
				return nil, fmt.Errorf(LoginCancelled)
			}
			parsed, err := parseAnthropicPaste(*answer, verifier)
			if err != nil {
				return nil, err
			}
			if parsed != nil {
				return parsed, nil
			}
			server.Cancel()
			placeholder := AnthropicRedirectURI
			prompt := ui.Prompt(OAuthPrompt{Message: "Paste the authorization code or full redirect URL:", Placeholder: &placeholder, AllowEmpty: false})
			select {
			case value, ok := <-prompt:
				if !ok || value == nil {
					return nil, fmt.Errorf(LoginCancelled)
				}
				parsed, err := parseAnthropicPaste(*value, verifier)
				if err != nil {
					return nil, err
				}
				if parsed == nil {
					return nil, fmt.Errorf("Missing authorization code")
				}
				return parsed, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
func RefreshAnthropicToken(ctx context.Context, client *http.Client, refresh string) (AnthropicCredentials, error) {
	return requestAnthropicToken(ctx, client, map[string]any{"grant_type": "refresh_token", "client_id": AnthropicClientID, "refresh_token": refresh}, "Anthropic token refresh", RefreshTimeoutMS, "")
}
func requestAnthropicToken(ctx context.Context, client *http.Client, body any, label string, timeout uint64, wireContext string) (AnthropicCredentials, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return AnthropicCredentials{}, err
	}
	transport := &ReqwestProviderHttp{Client: client}
	response, err := transport.Request(ctx, ProviderHttpRequest{Method: ProviderHttpPost, URL: anthropicTokenURL, Headers: [][2]string{{"Content-Type", "application/json"}, {"Accept", "application/json"}}, Body: ptrString(string(b)), FollowRedirects: true}, timeout)
	if err != nil {
		return AnthropicCredentials{}, fmt.Errorf("%s request failed. url=%s;%s details=%v", label, anthropicTokenURL, wireContext, err)
	}
	if !response.OK() {
		return AnthropicCredentials{}, fmt.Errorf("%s request failed. url=%s;%s details=Error: HTTP request failed. status=%d; url=%s; body=%s", label, anthropicTokenURL, wireContext, response.Status, anthropicTokenURL, response.Body)
	}
	var token map[string]json.RawMessage
	if err = json.Unmarshal([]byte(response.Body), &token); err != nil {
		return AnthropicCredentials{}, fmt.Errorf("%s returned invalid JSON. url=%s; details=Error: %v", label, anthropicTokenURL, err)
	}
	var value anthropicToken
	if raw, ok := token["access_token"]; !ok || json.Unmarshal(raw, &value.Access) != nil || value.Access == "" {
		return AnthropicCredentials{}, fmt.Errorf("%s response missing field: access_token", label)
	}
	if raw, ok := token["refresh_token"]; !ok || json.Unmarshal(raw, &value.Refresh) != nil || value.Refresh == "" {
		return AnthropicCredentials{}, fmt.Errorf("%s response missing field: refresh_token", label)
	}
	raw, ok := token["expires_in"]
	var seconds float64
	if !ok || json.Unmarshal(raw, &seconds) != nil || seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return AnthropicCredentials{}, fmt.Errorf("%s response missing field: expires_in", label)
	}
	secs := int64(seconds)
	now := time.Now().UnixMilli()
	ms := int64(math.MaxInt64)
	if secs <= math.MaxInt64/1000 {
		ms = secs * 1000
	}
	expires := int64(math.MaxInt64)
	if now <= math.MaxInt64-ms {
		expires = now + ms
	}
	if expires >= math.MinInt64+anthropicExpirySkewMS {
		expires -= anthropicExpirySkewMS
	}
	return AnthropicCredentials{Access: value.Access, Refresh: value.Refresh, Expires: expires}, nil
}
