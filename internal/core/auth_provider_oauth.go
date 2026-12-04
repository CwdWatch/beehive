package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	OPENAI_CODEX_PROVIDER_ID   = "openai-codex"
	ANTHROPIC_PROVIDER_ID      = "anthropic"
	GITHUB_COPILOT_PROVIDER_ID = "github-copilot"
	XAI_PROVIDER_ID            = "xai"
)

// ProviderOAuth refreshes the built-in subscription-provider credentials.
type ProviderOAuth struct{ client *http.Client }

func NewProviderOAuth() *ProviderOAuth {
	return &ProviderOAuth{client: &http.Client{Timeout: 8 * time.Second}}
}

func (p *ProviderOAuth) APIKeyFor(_ string, credential AuthCredential) *string {
	if credential.Type != "oauth" {
		return nil
	}
	value := credential.Access
	return &value
}

func (p *ProviderOAuth) Refresh(provider string, data AuthStorageData) (AuthCredential, error) {
	credential, ok := data.Credential(provider)
	if !ok {
		return AuthCredential{}, fmt.Errorf("no stored credential")
	}
	if credential.Type != "oauth" || credential.Refresh == nil || *credential.Refresh == "" {
		return AuthCredential{}, fmt.Errorf("the stored credential has no refresh token")
	}
	switch provider {
	case OPENAI_CODEX_PROVIDER_ID:
		return p.refreshCodex(*credential.Refresh)
	case ANTHROPIC_PROVIDER_ID:
		return p.refreshAnthropic(*credential.Refresh)
	case GITHUB_COPILOT_PROVIDER_ID:
		return p.refreshCopilot(*credential.Refresh, credential.EnterpriseURL)
	case XAI_PROVIDER_ID:
		return p.refreshXAI(*credential.Refresh)
	default:
		return AuthCredential{}, fmt.Errorf("%s has no token refresh", provider)
	}
}

type oauthToken struct {
	Access    string `json:"access_token"`
	Refresh   string `json:"refresh_token"`
	ExpiresIn int64  `json:"expires_in"`
}

func (p *ProviderOAuth) postForm(endpoint string, values url.Values, headers map[string]string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(values.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var body map[string]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("OAuth endpoint returned invalid JSON: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var message string
		_ = json.Unmarshal(body["error_description"], &message)
		if message == "" {
			_ = json.Unmarshal(body["message"], &message)
		}
		if message == "" {
			message = resp.Status
		}
		return nil, fmt.Errorf("OAuth request failed (%s): %s", resp.Status, message)
	}
	return json.Marshal(body)
}

func (p *ProviderOAuth) tokenForm(endpoint string, values url.Values, headers map[string]string, keepRefresh string) (oauthToken, error) {
	raw, err := p.postForm(endpoint, values, headers)
	if err != nil {
		return oauthToken{}, err
	}
	var token oauthToken
	if err := json.Unmarshal(raw, &token); err != nil {
		return token, err
	}
	if token.Access == "" {
		return token, fmt.Errorf("OAuth response did not include an access token")
	}
	if token.Refresh == "" {
		token.Refresh = keepRefresh
	}
	if token.Refresh == "" {
		return token, fmt.Errorf("OAuth response did not include a refresh token")
	}
	token.ExpiresIn = max(token.ExpiresIn, 0)
	return token, nil
}

func (p *ProviderOAuth) refreshCodex(refresh string) (AuthCredential, error) {
	values := url.Values{"grant_type": {"refresh_token"}, "client_id": {"app_EMoamEEZ73f0CkXaXp7hrann"}, "refresh_token": {refresh}}
	token, err := p.tokenForm("https://auth.openai.com/oauth/token", values, nil, "")
	if err != nil {
		return AuthCredential{}, err
	}
	account, err := codexAccountID(token.Access)
	if err != nil {
		return AuthCredential{}, err
	}
	expiry := time.Now().UnixMilli() + token.ExpiresIn*1000
	return AuthCredential{Type: "oauth", Access: token.Access, Refresh: &token.Refresh, Expires: expiry, AccountID: &account}, nil
}

func codexAccountID(access string) (string, error) {
	parts := strings.Split(access, ".")
	if len(parts) < 2 {
		return "", fmt.Errorf("fresh Codex token did not include an account id")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("fresh Codex token did not include an account id")
	}
	var claims map[string]json.RawMessage
	if json.Unmarshal(payload, &claims) != nil {
		return "", fmt.Errorf("fresh Codex token did not include an account id")
	}
	var auth map[string]string
	_ = json.Unmarshal(claims["https://api.openai.com/auth"], &auth)
	if auth["chatgpt_account_id"] == "" {
		return "", fmt.Errorf("fresh Codex token did not include an account id")
	}
	return auth["chatgpt_account_id"], nil
}

func (p *ProviderOAuth) refreshAnthropic(refresh string) (AuthCredential, error) {
	values := url.Values{"grant_type": {"refresh_token"}, "client_id": {"9d1c250a-e61b-44d9-88ed-5944d1962f5e"}, "refresh_token": {refresh}}
	token, err := p.tokenForm("https://platform.claude.com/v1/oauth/token", values, nil, refresh)
	if err != nil {
		return AuthCredential{}, err
	}
	return AuthCredential{Type: "oauth", Access: token.Access, Refresh: &token.Refresh, Expires: time.Now().UnixMilli() + token.ExpiresIn*1000}, nil
}

func (p *ProviderOAuth) refreshCopilot(refresh string, enterprise *string) (AuthCredential, error) {
	endpoint := "https://api.individual.githubcopilot.com/copilot_internal/v2/token"
	if enterprise != nil && *enterprise != "" {
		domain := strings.TrimPrefix(strings.TrimPrefix(*enterprise, "https://"), "http://")
		domain = strings.TrimSuffix(domain, "/")
		endpoint = "https://api." + domain + "/copilot_internal/v2/token"
	}
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return AuthCredential{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+refresh)
	req.Header.Set("User-Agent", "GitHubCopilotChat/0.48.1")
	req.Header.Set("Editor-Version", "vscode/1.136.1")
	req.Header.Set("Editor-Plugin-Version", "copilot-chat/0.48.1")
	req.Header.Set("Copilot-Integration-Id", "vscode-chat")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req = req.WithContext(ctx)
	resp, err := p.client.Do(req)
	if err != nil {
		return AuthCredential{}, err
	}
	defer resp.Body.Close()
	var body struct {
		Token     string `json:"token"`
		ExpiresAt int64  `json:"expires_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return AuthCredential{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return AuthCredential{}, fmt.Errorf("Copilot token request failed (%s)", resp.Status)
	}
	if body.Token == "" {
		return AuthCredential{}, fmt.Errorf("Copilot token response did not include a token")
	}
	return AuthCredential{Type: "oauth", Access: body.Token, Refresh: &refresh, Expires: body.ExpiresAt*1000 - int64(5*time.Minute/time.Millisecond), EnterpriseURL: enterprise}, nil
}

func (p *ProviderOAuth) refreshXAI(refresh string) (AuthCredential, error) {
	values := url.Values{"grant_type": {"refresh_token"}, "client_id": {"b1a00492-073a-47ea-816f-4c329264a828"}, "refresh_token": {refresh}}
	token, err := p.tokenForm("https://auth.x.ai/oauth2/token", values, nil, refresh)
	if err != nil {
		return AuthCredential{}, err
	}
	return AuthCredential{Type: "oauth", Access: token.Access, Refresh: &token.Refresh, Expires: time.Now().UnixMilli() + token.ExpiresIn*1000}, nil
}
