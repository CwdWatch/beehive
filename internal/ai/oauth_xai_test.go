package ai

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"time"
)

type xaiScriptedHTTP struct {
	responses map[string][]ProviderHttpResponse
	requests  []ProviderHttpRequest
}

func (h *xaiScriptedHTTP) Request(_ context.Context, request ProviderHttpRequest, _ uint64) (ProviderHttpResponse, error) {
	h.requests = append(h.requests, request)
	queued := h.responses[request.URL]
	if len(queued) == 0 {
		return ProviderHttpResponse{}, errors.New("unexpected request")
	}
	h.responses[request.URL] = queued[1:]
	return queued[0], nil
}

type xaiTestUI struct {
	url          string
	instructions *string
	cancelled    bool
}

func (ui *xaiTestUI) OnAuth(authURL string, instructions *string) {
	ui.url = authURL
	ui.instructions = instructions
}
func (*xaiTestUI) OnProgress(string)                 {}
func (ui *xaiTestUI) IsCancelled() bool              { return ui.cancelled }
func (*xaiTestUI) ManualCodeInput() <-chan *string   { return nil }
func (*xaiTestUI) Prompt(OAuthPrompt) <-chan *string { return nil }

func TestLoginXaiCompletesDeviceFlow(t *testing.T) {
	http := &xaiScriptedHTTP{responses: map[string][]ProviderHttpResponse{
		xaiDeviceCodeURL: {{Status: 200, Body: `{"device_code":"device-1","user_code":"GROK-1234","verification_uri":"https://auth.x.ai/activate","interval":0.001,"expires_in":900}`}},
		xaiTokenURL:      {{Status: 200, Body: `{"access_token":"access","refresh_token":"refresh","expires_in":3600}`}},
	}}
	ui := &xaiTestUI{}
	started := time.Now()
	credentials, err := LoginXai(context.Background(), http, ui)
	if err != nil {
		t.Fatal(err)
	}
	if credentials.Access != "access" || credentials.Refresh != "refresh" {
		t.Fatalf("credentials = %+v", credentials)
	}
	if skew := credentials.Expires - (started.UnixMilli() + 3_300_000); skew < -10_000 || skew > 10_000 {
		t.Fatalf("expiry skew = %dms", skew)
	}
	if ui.url != "https://auth.x.ai/activate" || ui.instructions == nil || *ui.instructions != "Enter code: GROK-1234" {
		t.Fatalf("auth UI = %q, %v", ui.url, ui.instructions)
	}
	if len(http.requests) != 2 || http.requests[0].FollowRedirects || http.requests[1].FollowRedirects {
		t.Fatalf("requests = %#v", http.requests)
	}
	form, err := url.ParseQuery(*http.requests[0].Body)
	if err != nil || form.Get("client_id") != XAIClientID || form.Get("referrer") != "beehive" || form.Get("scope") != xaiScope {
		t.Fatalf("device request form = %q, %v", *http.requests[0].Body, err)
	}
}

func TestRefreshXaiKeepsPriorRefreshToken(t *testing.T) {
	http := &xaiScriptedHTTP{responses: map[string][]ProviderHttpResponse{
		xaiTokenURL: {{Status: 200, Body: `{"access_token":"new-access","expires_in":3600}`}},
	}}
	before := time.Now().UnixMilli()
	credentials, err := RefreshXaiToken(http, "prior-refresh")
	if err != nil {
		t.Fatal(err)
	}
	if credentials.Access != "new-access" || credentials.Refresh != "prior-refresh" {
		t.Fatalf("credentials = %+v", credentials)
	}
	if credentials.Expires < before+3_290_000 || credentials.Expires > time.Now().UnixMilli()+3_310_000 {
		t.Fatalf("expiry = %d", credentials.Expires)
	}
	if len(http.requests) != 1 || http.requests[0].FollowRedirects {
		t.Fatalf("refresh request = %#v", http.requests)
	}
}

func TestXaiVerificationURIRequiresTrustedHTTPS(t *testing.T) {
	for _, raw := range []string{"http://auth.x.ai/activate", "https://user@auth.x.ai/activate", "https://auth.x.ai/a b", "https:///activate"} {
		if _, err := validateXaiVerificationURI(raw); err == nil {
			t.Errorf("accepted untrusted URI %q", raw)
		}
	}
	got, err := validateXaiVerificationURI("https://auth.x.ai/activate")
	if err != nil || got != "https://auth.x.ai/activate" {
		t.Fatalf("trusted URI = %q, %v", got, err)
	}
}
