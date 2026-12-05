package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"
)

const GitHubCopilotClientID = "Iv1.b507a08c87ecfe98"
const GitHubCopilotClientUserAgent = "GitHubCopilotChat/0.48.1"
const GitHubCopilotDefaultTokenTimeoutMS uint64 = 30_000
const GitHubCopilotRefreshTimeoutMS uint64 = 8_000
const githubCopilotExpirySkewMS int64 = 5 * 60 * 1000

var githubCopilotClientHeaders = [4][2]string{
	{"User-Agent", GitHubCopilotClientUserAgent},
	{"Editor-Version", "vscode/1.136.1"},
	{"Editor-Plugin-Version", "copilot-chat/0.48.1"},
	{"Copilot-Integration-Id", "vscode-chat"},
}

type GitHubCopilotCredentials struct {
	Access        string  `json:"access"`
	Refresh       string  `json:"refresh"`
	Expires       int64   `json:"expires"`
	EnterpriseURL *string `json:"enterpriseUrl,omitempty"`
}

type githubCopilotDeviceCode struct {
	deviceCode      string
	userCode        string
	verificationURI string
	interval        uint64
	expiresIn       uint64
}

type githubCopilotURLs struct {
	deviceCode   string
	accessToken  string
	copilotToken string
}

func NormalizeGitHubCopilotDomain(input string) *string {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return nil
	}
	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + candidate
	}
	parsed, err := url.Parse(candidate)
	if err != nil || parsed.Hostname() == "" {
		return nil
	}
	host := strings.ToLower(parsed.Hostname())
	return &host
}

func GetBaseURLFromCopilotToken(token string) *string {
	const marker = "proxy-ep="
	index := strings.Index(token, marker)
	if index < 0 {
		return nil
	}
	host := strings.SplitN(token[index+len(marker):], ";", 2)[0]
	if host == "" {
		return nil
	}
	if strings.HasPrefix(host, "proxy.") {
		host = "api." + strings.TrimPrefix(host, "proxy.")
	}
	baseURL := "https://" + host
	return &baseURL
}

func GetGitHubCopilotBaseURL(token, enterpriseDomain *string) string {
	if token != nil {
		if baseURL := GetBaseURLFromCopilotToken(*token); baseURL != nil {
			return *baseURL
		}
	}
	if enterpriseDomain != nil {
		return "https://copilot-api." + *enterpriseDomain
	}
	return "https://api.individual.githubcopilot.com"
}

func LoginGitHubCopilot(ctx context.Context, client ProviderHttp, ui OAuthLoginUi) (GitHubCopilotCredentials, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ui.IsCancelled() {
		return GitHubCopilotCredentials{}, errors.New(LoginCancelled)
	}
	answer, err := waitGitHubCopilotPrompt(ctx, ui, OAuthPrompt{
		Message:     "GitHub Enterprise URL/domain (blank for github.com)",
		Placeholder: stringPointer("company.ghe.com"),
		AllowEmpty:  true,
	})
	if err != nil {
		return GitHubCopilotCredentials{}, err
	}
	if answer == nil {
		return GitHubCopilotCredentials{}, errors.New(LoginCancelled)
	}
	if ui.IsCancelled() {
		return GitHubCopilotCredentials{}, errors.New(LoginCancelled)
	}
	trimmed := strings.TrimSpace(*answer)
	enterpriseDomain := NormalizeGitHubCopilotDomain(*answer)
	if trimmed != "" && enterpriseDomain == nil {
		return GitHubCopilotCredentials{}, errors.New("Invalid GitHub Enterprise URL/domain")
	}
	domain := "github.com"
	if enterpriseDomain != nil {
		domain = *enterpriseDomain
	}
	device, err := startGitHubCopilotDeviceFlow(ctx, client, domain)
	if err != nil {
		return GitHubCopilotCredentials{}, err
	}
	ui.OnAuth(device.verificationURI, stringPointer("Enter code: "+device.userCode))
	githubAccessToken, err := pollForGitHubAccessToken(ctx, client, domain, device, ui)
	if err != nil {
		return GitHubCopilotCredentials{}, err
	}
	credentials, err := RefreshGitHubCopilotToken(ctx, client, githubAccessToken, enterpriseDomain)
	if err != nil {
		return GitHubCopilotCredentials{}, err
	}
	ui.OnProgress("Enabling models...")
	enableAllGitHubCopilotModels(ctx, client, credentials.Access, enterpriseDomain)
	return credentials, nil
}

func waitGitHubCopilotPrompt(ctx context.Context, ui OAuthLoginUi, prompt OAuthPrompt) (*string, error) {
	answers := ui.Prompt(prompt)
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
		case answer, ok := <-answers:
			if !ok {
				return nil, nil
			}
			return answer, nil
		}
	}
}

func RefreshGitHubCopilotToken(ctx context.Context, client ProviderHttp, githubAccessToken string, enterpriseDomain *string) (GitHubCopilotCredentials, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	domain := "github.com"
	if enterpriseDomain != nil {
		domain = *enterpriseDomain
	}
	urls := githubCopilotURLsFor(domain)
	headers := [][2]string{
		{"Accept", "application/json"},
		{"Authorization", "Bearer " + githubAccessToken},
	}
	for _, header := range githubCopilotClientHeaders {
		headers = append(headers, header)
	}
	response, err := client.Request(ctx, ProviderHttpRequest{
		Method: ProviderHttpGet, URL: urls.copilotToken, Headers: headers, FollowRedirects: true,
	}, GitHubCopilotRefreshTimeoutMS)
	if err != nil {
		return GitHubCopilotCredentials{}, err
	}
	if !response.OK() {
		return GitHubCopilotCredentials{}, fmt.Errorf("%d %s: %s", response.Status, githubCopilotStatusText(response.Status), response.Body)
	}
	parsed, err := parseGitHubCopilotJSON(response.Body)
	if err != nil {
		return GitHubCopilotCredentials{}, errors.New("Invalid Copilot token response")
	}
	token, ok := parsed["token"].(string)
	if !ok || token == "" {
		return GitHubCopilotCredentials{}, errors.New("Invalid Copilot token response fields")
	}
	expiresAt, ok := parsed["expires_at"].(float64)
	if !ok || math.IsNaN(expiresAt) || math.IsInf(expiresAt, 0) || expiresAt <= 0 {
		return GitHubCopilotCredentials{}, errors.New("Invalid Copilot token response fields")
	}
	milliseconds := expiresAt * 1000
	var expires int64
	if milliseconds >= float64(math.MaxInt64) {
		expires = math.MaxInt64
	} else if milliseconds <= float64(math.MinInt64) {
		expires = math.MinInt64
	} else {
		expires = int64(milliseconds)
	}
	if expires < math.MinInt64+githubCopilotExpirySkewMS {
		expires = math.MinInt64
	} else {
		expires -= githubCopilotExpirySkewMS
	}
	return GitHubCopilotCredentials{Access: token, Refresh: githubAccessToken, Expires: expires, EnterpriseURL: enterpriseDomain}, nil
}

func enableAllGitHubCopilotModels(ctx context.Context, client ProviderHttp, token string, enterpriseDomain *string) {
	baseURL := GetGitHubCopilotBaseURL(&token, enterpriseDomain)
	for _, model := range GetModels("github-copilot") {
		headers := [][2]string{
			{"Content-Type", "application/json"},
			{"Authorization", "Bearer " + token},
		}
		for _, header := range githubCopilotClientHeaders {
			headers = append(headers, header)
		}
		headers = append(headers, [2]string{"openai-intent", "chat-policy"}, [2]string{"x-interaction-type", "chat-policy"})
		body := `{"state":"enabled"}`
		_, _ = client.Request(ctx, ProviderHttpRequest{
			Method:          ProviderHttpPost,
			URL:             fmt.Sprintf("%s/models/%s/policy", baseURL, model.ID),
			Headers:         headers,
			Body:            &body,
			FollowRedirects: true,
		}, GitHubCopilotDefaultTokenTimeoutMS)
	}
}

func githubCopilotURLsFor(domain string) githubCopilotURLs {
	return githubCopilotURLs{
		deviceCode:   "https://" + domain + "/login/device/code",
		accessToken:  "https://" + domain + "/login/oauth/access_token",
		copilotToken: "https://api." + domain + "/copilot_internal/v2/token",
	}
}

func startGitHubCopilotDeviceFlow(ctx context.Context, client ProviderHttp, domain string) (githubCopilotDeviceCode, error) {
	urls := githubCopilotURLsFor(domain)
	body := encodeGitHubCopilotForm([][2]string{{"client_id", GitHubCopilotClientID}, {"scope", "read:user"}})
	response, err := client.Request(ctx, ProviderHttpRequest{
		Method: ProviderHttpPost,
		URL:    urls.deviceCode,
		Headers: [][2]string{
			{"Accept", "application/json"},
			{"Content-Type", "application/x-www-form-urlencoded"},
			{"User-Agent", GitHubCopilotClientUserAgent},
		},
		Body:            &body,
		FollowRedirects: true,
	}, GitHubCopilotDefaultTokenTimeoutMS)
	if err != nil {
		return githubCopilotDeviceCode{}, err
	}
	if !response.OK() {
		return githubCopilotDeviceCode{}, fmt.Errorf("%d %s: %s", response.Status, githubCopilotStatusText(response.Status), response.Body)
	}
	parsed, err := parseGitHubCopilotJSON(response.Body)
	if err != nil {
		return githubCopilotDeviceCode{}, errors.New("Invalid device code response")
	}
	deviceCode, deviceOK := parsed["device_code"].(string)
	userCode, userOK := parsed["user_code"].(string)
	verificationURI, uriOK := parsed["verification_uri"].(string)
	interval, intervalOK := parsed["interval"].(float64)
	expiresIn, expiresOK := parsed["expires_in"].(float64)
	if !deviceOK || deviceCode == "" || !userOK || userCode == "" || !uriOK || verificationURI == "" ||
		!intervalOK || math.IsNaN(interval) || math.IsInf(interval, 0) || interval < 0 ||
		!expiresOK || math.IsNaN(expiresIn) || math.IsInf(expiresIn, 0) || expiresIn < 0 {
		return githubCopilotDeviceCode{}, errors.New("Invalid device code response fields")
	}
	return githubCopilotDeviceCode{
		deviceCode: deviceCode, userCode: userCode, verificationURI: verificationURI,
		interval: floatSecondsToUint64(interval), expiresIn: floatSecondsToUint64(expiresIn),
	}, nil
}

func pollForGitHubAccessToken(ctx context.Context, client ProviderHttp, domain string, device githubCopilotDeviceCode, ui OAuthLoginUi) (string, error) {
	urls := githubCopilotURLsFor(domain)
	deadline := time.Now().Add(githubCopilotDurationSeconds(device.expiresIn))
	intervalMS := device.interval * 1000
	if device.interval > ^uint64(0)/1000 {
		intervalMS = ^uint64(0)
	}
	if intervalMS < 1000 {
		intervalMS = 1000
	}
	intervalMultiplier := 1.2
	slowDownResponses := uint64(0)
	for time.Now().Before(deadline) {
		if ui.IsCancelled() {
			return "", errors.New(LoginCancelled)
		}
		remaining := time.Until(deadline)
		waitMS := math.Ceil(float64(intervalMS) * intervalMultiplier)
		if waitMS > float64(remaining.Milliseconds()) {
			waitMS = float64(remaining.Milliseconds())
		}
		if waitMS > 0 {
			maxWaitMS := float64(math.MaxInt64 / int64(time.Millisecond))
			if waitMS > maxWaitMS {
				waitMS = maxWaitMS
			}
			err := CancelAwareSleep(ctx, ui.IsCancelled, time.Duration(int64(waitMS))*time.Millisecond)
			if err != nil {
				if ui.IsCancelled() {
					return "", errors.New(LoginCancelled)
				}
				return "", err
			}
		}
		body := encodeGitHubCopilotForm([][2]string{
			{"client_id", GitHubCopilotClientID},
			{"device_code", device.deviceCode},
			{"grant_type", "urn:ietf:params:oauth:grant-type:device_code"},
		})
		response, err := client.Request(ctx, ProviderHttpRequest{
			Method: ProviderHttpPost,
			URL:    urls.accessToken,
			Headers: [][2]string{
				{"Accept", "application/json"},
				{"Content-Type", "application/x-www-form-urlencoded"},
				{"User-Agent", GitHubCopilotClientUserAgent},
			},
			Body:            &body,
			FollowRedirects: true,
		}, GitHubCopilotDefaultTokenTimeoutMS)
		if err != nil {
			return "", err
		}
		if !response.OK() {
			return "", fmt.Errorf("%d %s: %s", response.Status, githubCopilotStatusText(response.Status), response.Body)
		}
		parsed, err := parseGitHubCopilotJSON(response.Body)
		if err != nil {
			return "", errors.New("Invalid device code response")
		}
		if accessToken, ok := parsed["access_token"].(string); ok && accessToken != "" {
			return accessToken, nil
		}
		errorCode, _ := parsed["error"].(string)
		switch errorCode {
		case "authorization_pending":
		case "slow_down":
			slowDownResponses++
			advertised, ok := parsed["interval"].(float64)
			if ok && advertised > 0 {
				intervalMS = floatSecondsToMilliseconds(advertised)
			} else {
				if intervalMS > ^uint64(0)-5000 {
					intervalMS = ^uint64(0)
				} else {
					intervalMS += 5000
				}
				if intervalMS < 1000 {
					intervalMS = 1000
				}
			}
			intervalMultiplier = 1.4
		default:
			description, _ := parsed["error_description"].(string)
			suffix := ""
			if description != "" {
				suffix = ": " + description
			}
			return "", fmt.Errorf("Device flow failed: %s%s", errorCode, suffix)
		}
	}
	if slowDownResponses > 0 {
		return "", errors.New("Device flow timed out after one or more slow_down responses. This is often caused by clock drift in WSL or VM environments. Please sync or restart the VM clock and try again.")
	}
	return "", errors.New("Device flow timed out")
}

func encodeGitHubCopilotForm(pairs [][2]string) string {
	values := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		values = append(values, url.QueryEscape(pair[0])+"="+url.QueryEscape(pair[1]))
	}
	return strings.Join(values, "&")
}

func parseGitHubCopilotJSON(body string) (map[string]any, error) {
	var parsed any
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		return nil, err
	}
	object, _ := parsed.(map[string]any)
	if object == nil {
		object = map[string]any{}
	}
	return object, nil
}

func floatSecondsToUint64(seconds float64) uint64 {
	if seconds >= float64(^uint64(0)) {
		return ^uint64(0)
	}
	return uint64(seconds)
}

func floatSecondsToMilliseconds(seconds float64) uint64 {
	milliseconds := seconds * 1000
	if math.IsNaN(milliseconds) || milliseconds <= 0 {
		return 0
	}
	if math.IsInf(milliseconds, 0) || milliseconds >= float64(^uint64(0)) {
		return ^uint64(0)
	}
	return uint64(milliseconds)
}

func githubCopilotDurationSeconds(seconds uint64) time.Duration {
	maxSeconds := uint64(math.MaxInt64 / int64(time.Second))
	if seconds > maxSeconds {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(seconds) * time.Second
}

func githubCopilotStatusText(status uint16) string {
	switch status {
	case 400:
		return "Bad Request"
	case 401:
		return "Unauthorized"
	case 403:
		return "Forbidden"
	case 404:
		return "Not Found"
	case 408:
		return "Request Timeout"
	case 429:
		return "Too Many Requests"
	case 500:
		return "Internal Server Error"
	case 502:
		return "Bad Gateway"
	case 503:
		return "Service Unavailable"
	case 504:
		return "Gateway Timeout"
	default:
		return ""
	}
}
