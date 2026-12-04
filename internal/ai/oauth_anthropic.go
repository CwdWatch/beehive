package ai

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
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
		case ans, ok := <-manual:
			if ok && ans != nil {
				parsed, e := parseAnthropicPaste(*ans, verifier)
				if e != nil {
					return nil, e
				}
				if parsed != nil {
					return parsed, nil
				}
			}
			placeholder := AnthropicRedirectURI
			prompt := ui.Prompt(OAuthPrompt{Message: "Paste the authorization code or full redirect URL:", Placeholder: &placeholder})
			select {
			case v, ok := <-prompt:
				if !ok || v == nil {
					return nil, fmt.Errorf(LoginCancelled)
				}
				parsed, e := parseAnthropicPaste(*v, verifier)
				if e != nil {
					return nil, e
				}
				if parsed != nil {
					return parsed, nil
				}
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
	b, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Millisecond)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, anthropicTokenURL, strings.NewReader(string(b)))
	if e != nil {
		return AnthropicCredentials{}, e
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, e := client.Do(req)
	if e != nil {
		return AnthropicCredentials{}, fmt.Errorf("%s request failed. url=%s;%s details=%v", label, anthropicTokenURL, wireContext, e)
	}
	defer res.Body.Close()
	var raw json.RawMessage
	_ = json.NewDecoder(res.Body).Decode(&raw)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return AnthropicCredentials{}, fmt.Errorf("%s request failed. url=%s;%s details=Error: HTTP request failed. status=%d; url=%s; body=%s", label, anthropicTokenURL, wireContext, res.StatusCode, anthropicTokenURL, raw)
	}
	var t anthropicToken
	if e = json.Unmarshal(raw, &t); e != nil {
		return AnthropicCredentials{}, fmt.Errorf("%s returned invalid JSON. url=%s; details=Error: %v", label, anthropicTokenURL, e)
	}
	if t.Access == "" {
		return AnthropicCredentials{}, fmt.Errorf("%s response missing field: access_token", label)
	}
	if t.Refresh == "" {
		return AnthropicCredentials{}, fmt.Errorf("%s response missing field: refresh_token", label)
	}
	if t.ExpiresIn <= 0 {
		return AnthropicCredentials{}, fmt.Errorf("%s response missing field: expires_in", label)
	}
	return AnthropicCredentials{Access: t.Access, Refresh: t.Refresh, Expires: time.Now().UnixMilli() + int64(t.ExpiresIn)*1000 - anthropicExpirySkewMS}, nil
}
