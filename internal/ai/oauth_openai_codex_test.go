package ai

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

type openAICodexTestHTTP struct {
	response CodexHttpResponse
	err      error
	endpoint string
	body     string
	timeout  uint64
	calls    int
}

func (http *openAICodexTestHTTP) PostForm(_ context.Context, endpoint, body string, timeout uint64) (CodexHttpResponse, error) {
	http.endpoint = endpoint
	http.body = body
	http.timeout = timeout
	http.calls++
	return http.response, http.err
}

type openAICodexTestUI struct {
	manual    chan *string
	prompt    chan *string
	cancelled bool
}

func (*openAICodexTestUI) OnAuth(string, *string)               {}
func (*openAICodexTestUI) OnProgress(string)                    {}
func (ui *openAICodexTestUI) IsCancelled() bool                 { return ui.cancelled }
func (ui *openAICodexTestUI) ManualCodeInput() <-chan *string   { return ui.manual }
func (ui *openAICodexTestUI) Prompt(OAuthPrompt) <-chan *string { return ui.prompt }

func openAICodexTestToken(accountID string) string {
	payload := fmt.Sprintf(`{"%s":{"chatgpt_account_id":%q}}`, JWTClaimPath, accountID)
	return "e30." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".sig"
}

func TestRefreshOpenAICodexTokenUsesRefreshGrant(t *testing.T) {
	access := openAICodexTestToken("acct-1")
	http := &openAICodexTestHTTP{response: CodexHttpResponse{Status: 200, Body: fmt.Sprintf(`{"access_token":%q,"refresh_token":"r-new","expires_in":3600}`, access)}}
	credentials, err := RefreshOpenAICodexToken(http, "r-old")
	if err != nil {
		t.Fatal(err)
	}
	if credentials.Access != access || credentials.Refresh != "r-new" || credentials.AccountID != "acct-1" || credentials.Expires <= 0 {
		t.Fatalf("credentials = %+v", credentials)
	}
	form, err := url.ParseQuery(http.body)
	if err != nil || form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != "r-old" || form.Get("client_id") != OpenAICodexClientID {
		t.Fatalf("refresh form = %q, %v", http.body, err)
	}
	if http.endpoint != openAICodexTokenURL || http.timeout != OpenAICodexRefreshTimeoutMS || http.calls != 1 {
		t.Fatalf("request = %+v", http)
	}
}

func TestOpenAICodexAuthorizationCodeExchangeUsesPKCE(t *testing.T) {
	http := &openAICodexTestHTTP{response: CodexHttpResponse{Status: 200, Body: `{"access_token":"access","refresh_token":"refresh","expires_in":3600}`}}
	if _, err := exchangeOpenAICodexAuthorizationCode(context.Background(), http, "auth-code", "verifier-value"); err != nil {
		t.Fatal(err)
	}
	form, err := url.ParseQuery(http.body)
	if err != nil || form.Get("grant_type") != "authorization_code" || form.Get("client_id") != OpenAICodexClientID || form.Get("code") != "auth-code" || form.Get("code_verifier") != "verifier-value" || form.Get("redirect_uri") != openAICodexRedirectURI {
		t.Fatalf("exchange form = %q, %v", http.body, err)
	}
	if http.timeout != OpenAICodexDefaultTokenTimeoutMS {
		t.Fatalf("exchange timeout = %d", http.timeout)
	}
}

func TestOpenAICodexAuthorizationURLIncludesPKCEAndState(t *testing.T) {
	got, err := url.Parse(openAICodexAuthorizationURL("challenge-value", "state-value", "beehive test"))
	if err != nil {
		t.Fatal(err)
	}
	query := got.Query()
	for key, want := range map[string]string{
		"response_type": "code", "client_id": OpenAICodexClientID, "redirect_uri": openAICodexRedirectURI,
		"scope": openAICodexScope, "code_challenge": "challenge-value", "code_challenge_method": "S256",
		"state": "state-value", "id_token_add_organizations": "true", "codex_cli_simplified_flow": "true", "originator": "beehive test",
	} {
		if query.Get(key) != want {
			t.Errorf("query %s = %q, want %q", key, query.Get(key), want)
		}
	}
}

func TestWaitForOpenAICodexCodeUsesManualPasteAndChecksState(t *testing.T) {
	input := openAICodexTestString("https://localhost:1455/auth/callback?code=auth-code&state=expected")
	manual := make(chan *string, 1)
	manual <- input
	ui := &openAICodexTestUI{manual: manual}
	code, err := waitForOpenAICodexCode(context.Background(), DeadCodexCallbackServer(), ui, "expected")
	if err != nil || code != "auth-code" {
		t.Fatalf("manual callback = %q, %v", code, err)
	}

	mismatch := openAICodexTestString("code=auth-code&state=wrong")
	manual = make(chan *string, 1)
	manual <- mismatch
	ui = &openAICodexTestUI{manual: manual}
	if _, err := waitForOpenAICodexCode(context.Background(), DeadCodexCallbackServer(), ui, "expected"); err == nil || err.Error() != "State mismatch" {
		t.Fatalf("state mismatch error = %v", err)
	}
}

func TestOpenAICodexInvalidSuccessDoesNotLeakAccessToken(t *testing.T) {
	liveToken := "sk-live-sensitive"
	http := &openAICodexTestHTTP{response: CodexHttpResponse{Status: 200, Body: fmt.Sprintf(`{"access_token":%q}`, liveToken)}}
	_, err := postOpenAICodexToken(context.Background(), http, [][2]string{{"grant_type", "refresh_token"}}, "refresh", OpenAICodexRefreshTimeoutMS)
	if err == nil || !strings.Contains(err.Error(), "missing field: refresh_token") || strings.Contains(err.Error(), liveToken) {
		t.Fatalf("sanitized error = %v", err)
	}
}

func TestLoginOpenAICodexStopsWhenCancelled(t *testing.T) {
	http := &openAICodexTestHTTP{err: errors.New("unexpected request")}
	_, err := LoginOpenAICodex(context.Background(), http, &openAICodexTestUI{cancelled: true}, OpenAICodexDefaultOriginator)
	if err == nil || err.Error() != LoginCancelled || http.calls != 0 {
		t.Fatalf("cancelled login = %v; HTTP calls %d", err, http.calls)
	}
}

func openAICodexTestString(value string) *string { return &value }
