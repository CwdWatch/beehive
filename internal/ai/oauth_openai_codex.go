package ai

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"
)

const OpenAICodexClientID = "app_EMoamEEZ73f0CkXaXp7hrann"
const OpenAICodexDefaultOriginator = "beehive"
const OpenAICodexDefaultTokenTimeoutMS uint64 = 30_000
const OpenAICodexRefreshTimeoutMS uint64 = 8_000

const (
	openAICodexAuthorizeURL = "https://auth.openai.com/oauth/authorize"
	openAICodexTokenURL     = "https://auth.openai.com/oauth/token"
	openAICodexRedirectURI  = "http://localhost:1455/auth/callback"
	openAICodexScope        = "openid profile email offline_access"
	openAICodexInstructions = "A browser window should open. Complete login to finish."
	openAICodexPrompt       = "Paste the authorization code (or full redirect URL):"
)

type OpenAICodexCredentials struct {
	Access    string `json:"access"`
	Refresh   string `json:"refresh"`
	Expires   int64  `json:"expires"`
	AccountID string `json:"accountId"`
}

type openAICodexToken struct {
	access  string
	refresh string
	expires int64
}

func LoginOpenAICodex(ctx context.Context, client CodexHttp, ui OAuthLoginUi, originator string) (OpenAICodexCredentials, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ui.IsCancelled() {
		return OpenAICodexCredentials{}, errors.New(LoginCancelled)
	}
	verifier, challenge, err := GeneratePKCE()
	if err != nil {
		return OpenAICodexCredentials{}, err
	}
	stateBytes := make([]byte, 16)
	if _, err := rand.Read(stateBytes); err != nil {
		return OpenAICodexCredentials{}, fmt.Errorf("generate OAuth state: %w", err)
	}
	state := hex.EncodeToString(stateBytes)
	callback := StartCodexCallbackServer(state)
	defer callback.Close()
	ui.OnAuth(openAICodexAuthorizationURL(challenge, state, originator), stringPointer(openAICodexInstructions))
	code, err := waitForOpenAICodexCode(ctx, callback, ui, state)
	if err != nil {
		return OpenAICodexCredentials{}, err
	}
	if ui.IsCancelled() {
		return OpenAICodexCredentials{}, errors.New(LoginCancelled)
	}
	token, err := exchangeOpenAICodexAuthorizationCode(ctx, client, code, verifier)
	if err != nil {
		return OpenAICodexCredentials{}, err
	}
	accountID, err := ExtractAccountID(token.access)
	if err != nil {
		return OpenAICodexCredentials{}, errors.New("Failed to extract accountId from token")
	}
	return OpenAICodexCredentials{Access: token.access, Refresh: token.refresh, Expires: token.expires, AccountID: accountID}, nil
}

func RefreshOpenAICodexToken(client CodexHttp, refreshToken string) (OpenAICodexCredentials, error) {
	token, err := refreshOpenAICodexAccessToken(context.Background(), client, refreshToken)
	if err != nil {
		return OpenAICodexCredentials{}, err
	}
	accountID, err := ExtractAccountID(token.access)
	if err != nil {
		return OpenAICodexCredentials{}, errors.New("Failed to extract accountId from token")
	}
	return OpenAICodexCredentials{Access: token.access, Refresh: token.refresh, Expires: token.expires, AccountID: accountID}, nil
}

func waitForOpenAICodexCode(ctx context.Context, callback *CodexCallbackServer, ui OAuthLoginUi, state string) (string, error) {
	callbackCtx, cancelCallback := context.WithCancel(ctx)
	defer cancelCallback()
	callbackResult := make(chan struct {
		code *CodexCallbackCode
		err  error
	}, 1)
	go func() {
		code, err := callback.WaitForCode(callbackCtx)
		callbackResult <- struct {
			code *CodexCallbackCode
			err  error
		}{code: code, err: err}
	}()
	manual := ui.ManualCodeInput()
	ticker := time.NewTicker(OAuthCancelPollInterval)
	defer ticker.Stop()
	for {
		if ui.IsCancelled() {
			return "", errors.New(LoginCancelled)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		case result := <-callbackResult:
			if result.err != nil {
				if ctx.Err() != nil {
					return "", ctx.Err()
				}
				return "", result.err
			}
			if result.code != nil {
				return result.code.Code, nil
			}
			if manual != nil {
				answer, err := waitOpenAICodexAnswer(ctx, ui, manual)
				if err != nil {
					return "", err
				}
				if answer == nil {
					return "", errors.New(LoginCancelled)
				}
				code, err := parseOpenAICodexPaste(*answer, state)
				if err != nil {
					return "", err
				}
				if code != nil {
					return *code, nil
				}
				return promptForOpenAICodexCode(ctx, ui, state)
			}
			return promptForOpenAICodexCode(ctx, ui, state)
		case answer, ok := <-manual:
			if !ok || answer == nil {
				return "", errors.New(LoginCancelled)
			}
			code, err := parseOpenAICodexPaste(*answer, state)
			if err != nil {
				return "", err
			}
			if code != nil {
				return *code, nil
			}
			return promptForOpenAICodexCode(ctx, ui, state)
		}
	}
}

func promptForOpenAICodexCode(ctx context.Context, ui OAuthLoginUi, state string) (string, error) {
	answer, err := waitOpenAICodexAnswer(ctx, ui, ui.Prompt(OAuthPrompt{Message: openAICodexPrompt}))
	if err != nil {
		return "", err
	}
	if answer == nil {
		return "", errors.New(LoginCancelled)
	}
	code, err := parseOpenAICodexPaste(*answer, state)
	if err != nil {
		return "", err
	}
	if code == nil {
		return "", errors.New("Missing authorization code")
	}
	return *code, nil
}

func waitOpenAICodexAnswer(ctx context.Context, ui OAuthLoginUi, answer <-chan *string) (*string, error) {
	ticker := time.NewTicker(OAuthCancelPollInterval)
	defer ticker.Stop()
	for {
		if ui.IsCancelled() {
			return nil, errors.New(LoginCancelled)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		case value, ok := <-answer:
			if !ok {
				return nil, nil
			}
			return value, nil
		}
	}
}

func parseOpenAICodexPaste(input, expectedState string) (*string, error) {
	code, state := ParseAuthorizationInput(input)
	if state != nil && *state != expectedState {
		return nil, errors.New("State mismatch")
	}
	return code, nil
}

func openAICodexAuthorizationURL(challenge, state, originator string) string {
	pairs := [][2]string{
		{"response_type", "code"},
		{"client_id", OpenAICodexClientID},
		{"redirect_uri", openAICodexRedirectURI},
		{"scope", openAICodexScope},
		{"code_challenge", challenge},
		{"code_challenge_method", "S256"},
		{"state", state},
		{"id_token_add_organizations", "true"},
		{"codex_cli_simplified_flow", "true"},
		{"originator", originator},
	}
	values := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		values = append(values, url.QueryEscape(pair[0])+"="+url.QueryEscape(pair[1]))
	}
	return openAICodexAuthorizeURL + "?" + strings.Join(values, "&")
}

func exchangeOpenAICodexAuthorizationCode(ctx context.Context, client CodexHttp, code, verifier string) (openAICodexToken, error) {
	return postOpenAICodexToken(ctx, client, [][2]string{
		{"grant_type", "authorization_code"},
		{"client_id", OpenAICodexClientID},
		{"code", code},
		{"code_verifier", verifier},
		{"redirect_uri", openAICodexRedirectURI},
	}, "exchange", OpenAICodexDefaultTokenTimeoutMS)
}

func refreshOpenAICodexAccessToken(ctx context.Context, client CodexHttp, refreshToken string) (openAICodexToken, error) {
	return postOpenAICodexToken(ctx, client, [][2]string{
		{"grant_type", "refresh_token"},
		{"refresh_token", refreshToken},
		{"client_id", OpenAICodexClientID},
	}, "refresh", OpenAICodexRefreshTimeoutMS)
}

func postOpenAICodexToken(ctx context.Context, client CodexHttp, fields [][2]string, label string, timeoutMS uint64) (openAICodexToken, error) {
	values := make([]string, 0, len(fields))
	for _, pair := range fields {
		values = append(values, url.QueryEscape(pair[0])+"="+url.QueryEscape(pair[1]))
	}
	body := strings.Join(values, "&")
	response, err := client.PostForm(ctx, openAICodexTokenURL, body, timeoutMS)
	if err != nil {
		return openAICodexToken{}, fmt.Errorf("OpenAI Codex token %s error: %w", label, err)
	}
	if !response.OK() {
		text := response.Body
		if text == "" {
			text = fmt.Sprintf("HTTP %d", response.Status)
		}
		return openAICodexToken{}, fmt.Errorf("OpenAI Codex token %s failed (%d): %s", label, response.Status, text)
	}
	var parsed any
	if err := json.Unmarshal([]byte(response.Body), &parsed); err != nil {
		return openAICodexToken{}, fmt.Errorf("OpenAI Codex token %s response is not valid JSON", label)
	}
	bodyObject, _ := parsed.(map[string]any)
	if bodyObject == nil {
		bodyObject = map[string]any{}
	}
	access, ok := bodyObject["access_token"].(string)
	if !ok || access == "" {
		return openAICodexToken{}, fmt.Errorf("OpenAI Codex token %s response missing field: access_token", label)
	}
	refresh, ok := bodyObject["refresh_token"].(string)
	if !ok || refresh == "" {
		return openAICodexToken{}, fmt.Errorf("OpenAI Codex token %s response missing field: refresh_token", label)
	}
	expiresIn, ok := bodyObject["expires_in"].(float64)
	if !ok || math.IsNaN(expiresIn) || math.IsInf(expiresIn, 0) {
		return openAICodexToken{}, fmt.Errorf("OpenAI Codex token %s response missing field: expires_in", label)
	}
	milliseconds := expiresIn * 1000
	if milliseconds >= float64(math.MaxInt64) {
		milliseconds = float64(math.MaxInt64)
	} else if milliseconds < float64(math.MinInt64) {
		milliseconds = float64(math.MinInt64)
	}
	delta := int64(milliseconds)
	now := NowMS()
	expires := now + delta
	if delta > 0 && expires < now {
		expires = math.MaxInt64
	} else if delta < 0 && expires > now {
		expires = math.MinInt64
	}
	return openAICodexToken{access: access, refresh: refresh, expires: expires}, nil
}
