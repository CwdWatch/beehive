package ai

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
)

type githubCopilotTestHTTP struct {
	mu        sync.Mutex
	responses map[string][]ProviderHttpResponse
	fallback  *ProviderHttpResponse
	requests  []ProviderHttpRequest
	timeouts  []uint64
}

func (http *githubCopilotTestHTTP) Request(_ context.Context, request ProviderHttpRequest, timeout uint64) (ProviderHttpResponse, error) {
	http.mu.Lock()
	defer http.mu.Unlock()
	http.requests = append(http.requests, request)
	http.timeouts = append(http.timeouts, timeout)
	if queued := http.responses[request.URL]; len(queued) > 0 {
		http.responses[request.URL] = queued[1:]
		return queued[0], nil
	}
	if http.fallback != nil {
		return *http.fallback, nil
	}
	return ProviderHttpResponse{}, fmt.Errorf("%s was not scripted", request.URL)
}

type githubCopilotTestUI struct {
	answer       *string
	cancelled    bool
	cancelOnAuth bool
	authURL      string
	instructions *string
	progress     []string
}

func (ui *githubCopilotTestUI) OnAuth(authURL string, instructions *string) {
	ui.authURL = authURL
	ui.instructions = instructions
	if ui.cancelOnAuth {
		ui.cancelled = true
	}
}
func (ui *githubCopilotTestUI) OnProgress(message string)    { ui.progress = append(ui.progress, message) }
func (ui *githubCopilotTestUI) IsCancelled() bool            { return ui.cancelled }
func (*githubCopilotTestUI) ManualCodeInput() <-chan *string { return nil }
func (ui *githubCopilotTestUI) Prompt(OAuthPrompt) <-chan *string {
	answers := make(chan *string, 1)
	answers <- ui.answer
	return answers
}

func TestGitHubCopilotDomainAndBaseURLHelpers(t *testing.T) {
	if NormalizeGitHubCopilotDomain("  ") != nil || NormalizeGitHubCopilotDomain("not a domain") != nil {
		t.Fatal("invalid enterprise domains were accepted")
	}
	domain := NormalizeGitHubCopilotDomain(" https://Company.GHE.com/team/path ")
	if domain == nil || *domain != "company.ghe.com" {
		t.Fatalf("normalized domain = %v", domain)
	}
	if got := GetBaseURLFromCopilotToken("tid=1;proxy-ep=proxy.individual.githubcopilot.com;x=3"); got == nil || *got != "https://api.individual.githubcopilot.com" {
		t.Fatalf("proxy base URL = %v", got)
	}
	if GetBaseURLFromCopilotToken("tid=1") != nil {
		t.Fatal("token without proxy endpoint has a base URL")
	}
	enterprise := "company.ghe.com"
	if got := GetGitHubCopilotBaseURL(nil, &enterprise); got != "https://copilot-api.company.ghe.com" {
		t.Fatalf("enterprise fallback = %q", got)
	}
	token := "proxy-ep=proxy.enterprise.githubcopilot.com"
	if got := GetGitHubCopilotBaseURL(&token, &enterprise); got != "https://api.enterprise.githubcopilot.com" {
		t.Fatalf("token endpoint = %q", got)
	}
}

func TestLoginGitHubCopilotDeviceFlowEnablesModels(t *testing.T) {
	deviceURL := "https://github.com/login/device/code"
	accessURL := "https://github.com/login/oauth/access_token"
	copilotURL := "https://api.github.com/copilot_internal/v2/token"
	copilotToken := `{"token":"copilot-token","expires_at":4000000000}`
	http := &githubCopilotTestHTTP{
		responses: map[string][]ProviderHttpResponse{
			deviceURL:  {{Status: 200, Body: `{"device_code":"dev-1","user_code":"ABCD-1234","verification_uri":"https://github.com/login/device","interval":0,"expires_in":1}`}},
			accessURL:  {{Status: 200, Body: `{"access_token":"github-token"}`}},
			copilotURL: {{Status: 200, Body: copilotToken}},
		},
		fallback: &ProviderHttpResponse{Status: 200, Body: `{}`},
	}
	blank := ""
	ui := &githubCopilotTestUI{answer: &blank}
	credentials, err := LoginGitHubCopilot(context.Background(), http, ui)
	if err != nil {
		t.Fatal(err)
	}
	if credentials.Access != "copilot-token" || credentials.Refresh != "github-token" || credentials.EnterpriseURL != nil || credentials.Expires != 4_000_000_000_000-githubCopilotExpirySkewMS {
		t.Fatalf("credentials = %+v", credentials)
	}
	if ui.authURL != "https://github.com/login/device" || ui.instructions == nil || *ui.instructions != "Enter code: ABCD-1234" {
		t.Fatalf("auth display = %q / %v", ui.authURL, ui.instructions)
	}
	if len(ui.progress) != 1 || ui.progress[0] != "Enabling models..." {
		t.Fatalf("progress = %v", ui.progress)
	}
	var deviceRequest, pollRequest, refreshRequest ProviderHttpRequest
	policyRequests := make([]ProviderHttpRequest, 0)
	for _, request := range http.requests {
		switch request.URL {
		case deviceURL:
			deviceRequest = request
		case accessURL:
			pollRequest = request
		case copilotURL:
			refreshRequest = request
		default:
			if strings.Contains(request.URL, "/models/") {
				policyRequests = append(policyRequests, request)
			}
		}
	}
	deviceForm, err := url.ParseQuery(*deviceRequest.Body)
	if err != nil || deviceForm.Get("client_id") != GitHubCopilotClientID || deviceForm.Get("scope") != "read:user" {
		t.Fatalf("device form = %q, %v", *deviceRequest.Body, err)
	}
	pollForm, err := url.ParseQuery(*pollRequest.Body)
	if err != nil || pollForm.Get("device_code") != "dev-1" || pollForm.Get("grant_type") != "urn:ietf:params:oauth:grant-type:device_code" {
		t.Fatalf("poll form = %q, %v", *pollRequest.Body, err)
	}
	if requestHeader(refreshRequest, "Authorization") != "Bearer github-token" || requestHeader(refreshRequest, "Editor-Version") != "vscode/1.136.1" || requestHeader(refreshRequest, "Copilot-Integration-Id") != "vscode-chat" {
		t.Fatalf("refresh headers = %v", refreshRequest.Headers)
	}
	models := GetModels("github-copilot")
	if len(policyRequests) != len(models) {
		t.Fatalf("policy requests = %d, models = %d", len(policyRequests), len(models))
	}
	for _, request := range policyRequests {
		if request.Method != ProviderHttpPost || request.Body == nil || *request.Body != `{"state":"enabled"}` || requestHeader(request, "openai-intent") != "chat-policy" || requestHeader(request, "x-interaction-type") != "chat-policy" {
			t.Errorf("policy request = %+v", request)
		}
	}
}

func TestRefreshGitHubCopilotTokenUsesEnterpriseEndpoint(t *testing.T) {
	enterprise := "company.ghe.com"
	http := &githubCopilotTestHTTP{responses: map[string][]ProviderHttpResponse{
		"https://api.company.ghe.com/copilot_internal/v2/token": {{Status: 200, Body: `{"token":"copilot-e","expires_at":4000000000}`}},
	}}
	credentials, err := RefreshGitHubCopilotToken(context.Background(), http, "github-old", &enterprise)
	if err != nil {
		t.Fatal(err)
	}
	if credentials.Access != "copilot-e" || credentials.Refresh != "github-old" || credentials.EnterpriseURL == nil || *credentials.EnterpriseURL != enterprise || credentials.Expires != 4_000_000_000_000-githubCopilotExpirySkewMS {
		t.Fatalf("credentials = %+v", credentials)
	}
	if len(http.requests) != 1 || http.requests[0].Method != ProviderHttpGet || http.requests[0].URL != "https://api.company.ghe.com/copilot_internal/v2/token" || http.timeouts[0] != GitHubCopilotRefreshTimeoutMS {
		t.Fatalf("request = %+v; timeouts = %v", http.requests, http.timeouts)
	}
}

func TestLoginGitHubCopilotRejectsInvalidDomainAndHonorsCancellation(t *testing.T) {
	invalid := "not a domain"
	http := &githubCopilotTestHTTP{responses: map[string][]ProviderHttpResponse{}}
	_, err := LoginGitHubCopilot(context.Background(), http, &githubCopilotTestUI{answer: &invalid})
	if err == nil || err.Error() != "Invalid GitHub Enterprise URL/domain" || len(http.requests) != 0 {
		t.Fatalf("invalid domain = %v; requests = %v", err, http.requests)
	}

	blank := ""
	http = &githubCopilotTestHTTP{responses: map[string][]ProviderHttpResponse{
		"https://github.com/login/device/code": {{Status: 200, Body: `{"device_code":"dev","user_code":"CODE","verification_uri":"https://github.com/login/device","interval":0,"expires_in":900}`}},
	}}
	_, err = LoginGitHubCopilot(context.Background(), http, &githubCopilotTestUI{answer: &blank, cancelOnAuth: true})
	if err == nil || err.Error() != LoginCancelled {
		t.Fatalf("cancelled polling = %v", err)
	}
	for _, request := range http.requests {
		if request.URL == "https://github.com/login/oauth/access_token" {
			t.Fatal("cancelled polling still made an access-token request")
		}
	}
}

func TestGitHubCopilotHTTPFailureReportsStatus(t *testing.T) {
	http := &githubCopilotTestHTTP{responses: map[string][]ProviderHttpResponse{
		"https://github.com/login/device/code": {{Status: 500, Body: "boom"}},
	}}
	blank := ""
	_, err := LoginGitHubCopilot(context.Background(), http, &githubCopilotTestUI{answer: &blank})
	if err == nil || err.Error() != "500 Internal Server Error: boom" {
		t.Fatalf("device flow error = %v", err)
	}
}

func requestHeader(request ProviderHttpRequest, name string) string {
	for _, header := range request.Headers {
		if header[0] == name {
			return header[1]
		}
	}
	return ""
}
