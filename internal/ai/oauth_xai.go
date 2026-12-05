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

const XAIClientID = "b1a00492-073a-47ea-816f-4c329264a828"
const XAIRequestTimeoutMS uint64 = 30_000
const XAIRefreshTimeoutMS uint64 = 8_000

const (
	xaiScope               = "openid profile email offline_access grok-cli:access api:access"
	xaiDeviceCodeURL       = "https://auth.x.ai/oauth2/device/code"
	xaiTokenURL            = "https://auth.x.ai/oauth2/token"
	xaiRefreshSkewMS int64 = 5 * 60 * 1000
	xaiDefaultPollMS       = 5000
)

type XaiCredentials struct {
	Access  string `json:"access"`
	Refresh string `json:"refresh"`
	Expires int64  `json:"expires"`
}

type xaiResponse struct {
	ok     bool
	status uint16
	body   map[string]any
}

func LoginXai(ctx context.Context, client ProviderHttp, ui OAuthLoginUi) (XaiCredentials, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ui.IsCancelled() {
		return XaiCredentials{}, errors.New(LoginCancelled)
	}
	device, err := postXaiForm(ctx, client, ui, xaiDeviceCodeURL, [][2]string{{"client_id", XAIClientID}, {"scope", xaiScope}, {"referrer", "beehive"}}, XAIRequestTimeoutMS)
	if err != nil {
		return XaiCredentials{}, err
	}
	if !device.ok {
		return XaiCredentials{}, errors.New(xaiRequestFailure("device authorization", device))
	}
	deviceCode, err := requiredXaiString(device.body, "device_code")
	if err != nil {
		return XaiCredentials{}, err
	}
	userCode, err := requiredXaiString(device.body, "user_code")
	if err != nil {
		return XaiCredentials{}, err
	}
	validUserCode := userCode != ""
	for _, r := range userCode {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			validUserCode = false
			break
		}
	}
	if !validUserCode {
		return XaiCredentials{}, errors.New("Invalid xAI OAuth response field: user_code")
	}
	verificationRaw, err := requiredXaiString(device.body, "verification_uri")
	if err != nil {
		return XaiCredentials{}, err
	}
	verification, err := validateXaiVerificationURI(verificationRaw)
	if err != nil {
		return XaiCredentials{}, err
	}
	expiresIn, err := positiveXaiSeconds(device.body["expires_in"])
	if err != nil {
		return XaiCredentials{}, err
	}
	intervalMS := int64(xaiDefaultPollMS)
	if nextMS, valid := positiveXaiInterval(device.body["interval"]); valid {
		intervalMS = max(nextMS, 1000)
	}
	ui.OnAuth(verification, stringPointer("Enter code: "+userCode))
	deadlineSpan := time.Duration(math.MaxInt64)
	if expiresIn <= math.MaxInt64/int64(time.Second) {
		deadlineSpan = time.Duration(expiresIn) * time.Second
	}
	deadline := time.Now().Add(deadlineSpan)
	for time.Now().Before(deadline) {
		remaining := time.Until(deadline)
		delay := remaining
		if intervalMS <= math.MaxInt64/int64(time.Millisecond) {
			interval := time.Duration(intervalMS) * time.Millisecond
			if interval < delay {
				delay = interval
			}
		}
		if err := CancelAwareSleep(ctx, ui.IsCancelled, delay); err != nil {
			if ui.IsCancelled() {
				return XaiCredentials{}, errors.New(LoginCancelled)
			}
			return XaiCredentials{}, err
		}
		if !time.Now().Before(deadline) {
			break
		}
		remainingMS := time.Until(deadline).Milliseconds()
		if remainingMS <= 0 {
			break
		}
		tokenResponse, err := postXaiForm(ctx, client, ui, xaiTokenURL, [][2]string{{"grant_type", "urn:ietf:params:oauth:grant-type:device_code"}, {"client_id", XAIClientID}, {"device_code", deviceCode}}, uint64(remainingMS))
		if err != nil {
			return XaiCredentials{}, err
		}
		if tokenResponse.ok {
			return xaiCredentialsFromResponse(tokenResponse.body, nil)
		}
		switch tokenResponse.body["error"] {
		case "authorization_pending":
		case "slow_down":
			nextMS, valid := positiveXaiInterval(tokenResponse.body["interval"])
			if valid {
				intervalMS = max(saturatingAddXai(intervalMS, 5000), nextMS)
			} else {
				intervalMS = saturatingAddXai(intervalMS, 5000)
			}
		case "access_denied", "authorization_denied":
			return XaiCredentials{}, errors.New("xAI device authorization was denied")
		case "expired_token":
			return XaiCredentials{}, errors.New("xAI device code expired; sign in again")
		default:
			return XaiCredentials{}, errors.New(xaiRequestFailure("device token polling", tokenResponse))
		}
	}
	return XaiCredentials{}, errors.New("xAI device code expired; sign in again")
}

func RefreshXaiToken(client ProviderHttp, refreshToken string) (XaiCredentials, error) {
	response, err := postXaiForm(context.Background(), client, xaiNoCancel{}, xaiTokenURL, [][2]string{{"grant_type", "refresh_token"}, {"client_id", XAIClientID}, {"refresh_token", refreshToken}}, XAIRefreshTimeoutMS)
	if err != nil {
		return XaiCredentials{}, err
	}
	if !response.ok {
		return XaiCredentials{}, errors.New(xaiRequestFailure("token refresh", response))
	}
	return xaiCredentialsFromResponse(response.body, &refreshToken)
}

type xaiNoCancel struct{}

func (xaiNoCancel) OnAuth(string, *string)            {}
func (xaiNoCancel) OnProgress(string)                 {}
func (xaiNoCancel) IsCancelled() bool                 { return false }
func (xaiNoCancel) ManualCodeInput() <-chan *string   { return nil }
func (xaiNoCancel) Prompt(OAuthPrompt) <-chan *string { return nil }

func postXaiForm(ctx context.Context, client ProviderHttp, ui OAuthLoginUi, endpoint string, fields [][2]string, timeoutMS uint64) (*xaiResponse, error) {
	if ui.IsCancelled() {
		return nil, errors.New(LoginCancelled)
	}
	values := make([]string, 0, len(fields))
	for _, field := range fields {
		values = append(values, url.QueryEscape(field[0])+"="+url.QueryEscape(field[1]))
	}
	response, err := client.Request(ctx, ProviderHttpRequest{
		Method:          ProviderHttpPost,
		URL:             endpoint,
		Headers:         [][2]string{{"Accept", "application/json"}, {"Content-Type", "application/x-www-form-urlencoded"}},
		Body:            stringPointer(strings.Join(values, "&")),
		FollowRedirects: false,
	}, min(timeoutMS, XAIRequestTimeoutMS))
	if err != nil {
		if ui.IsCancelled() {
			return nil, errors.New(LoginCancelled)
		}
		var httpErr *ProviderHttpError
		if errors.As(err, &httpErr) && httpErr.Kind == ProviderHttpTimeout {
			return nil, errors.New("xAI OAuth request timed out. Try signing in again.")
		}
		return nil, errors.New("xAI OAuth request failed. Check your connection and try again.")
	}
	if ui.IsCancelled() {
		return nil, errors.New(LoginCancelled)
	}
	var parsed any
	if err := json.Unmarshal([]byte(response.Body), &parsed); err != nil {
		return nil, fmt.Errorf("xAI OAuth returned invalid JSON (HTTP %d)", response.Status)
	}
	body, _ := parsed.(map[string]any)
	if body == nil {
		body = map[string]any{}
	}
	return &xaiResponse{ok: response.OK(), status: response.Status, body: body}, nil
}

func xaiRequestFailure(action string, response *xaiResponse) string {
	suffix := ""
	if response.body["error"] == "invalid_grant" {
		suffix = ": authorization expired or revoked; sign in again"
	}
	return fmt.Sprintf("xAI OAuth %s failed (HTTP %d)%s", action, response.status, suffix)
}

func xaiCredentialsFromResponse(body map[string]any, previousRefresh *string) (XaiCredentials, error) {
	access, err := requiredXaiString(body, "access_token")
	if err != nil {
		return XaiCredentials{}, err
	}
	refreshValue, exists := body["refresh_token"]
	var refresh string
	if !exists {
		if previousRefresh == nil {
			return XaiCredentials{}, errors.New("Invalid xAI OAuth response field: refresh_token")
		}
		refresh = *previousRefresh
	} else {
		var ok bool
		refresh, ok = refreshValue.(string)
		if !ok || strings.TrimSpace(refresh) == "" {
			return XaiCredentials{}, errors.New("Invalid xAI OAuth response field: refresh_token")
		}
	}
	expiresRaw, exists := body["expires_in"]
	if !exists {
		expiresRaw = float64(3600)
	}
	seconds, err := positiveXaiSeconds(expiresRaw)
	if err != nil {
		return XaiCredentials{}, err
	}
	lifetimeMS := int64(math.MaxInt64)
	if seconds <= math.MaxInt64/1000 {
		lifetimeMS = seconds * 1000
	}
	skew := min(xaiRefreshSkewMS, lifetimeMS/2)
	return XaiCredentials{Access: access, Refresh: refresh, Expires: saturatingAddXai(saturatingAddXai(NowMS(), lifetimeMS), -skew)}, nil
}

func requiredXaiString(body map[string]any, field string) (string, error) {
	value, ok := body[field].(string)
	if !ok || strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("Invalid xAI OAuth response field: %s", field)
	}
	return value, nil
}

func positiveXaiSeconds(value any) (int64, error) {
	seconds, ok := value.(float64)
	if !ok || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 {
		return 0, errors.New("Invalid xAI OAuth response field: expires_in")
	}
	if seconds >= float64(math.MaxInt64) {
		return math.MaxInt64, nil
	}
	return int64(seconds), nil
}

func positiveXaiInterval(value any) (int64, bool) {
	seconds, ok := value.(float64)
	if !ok || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 {
		return 0, false
	}
	if seconds >= float64(math.MaxInt64)/1000 {
		return math.MaxInt64, true
	}
	return int64(seconds * 1000), true
}

func validateXaiVerificationURI(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	untrusted := err != nil
	if !untrusted {
		untrusted = !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" || parsed.User != nil
	}
	for _, r := range raw {
		if r <= 0x20 || r >= 0x7f && r <= 0x9f {
			untrusted = true
			break
		}
	}
	if untrusted {
		return "", errors.New("Untrusted verification URI in xAI OAuth response")
	}
	return parsed.String(), nil
}

func saturatingAddXai(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	if b < 0 && a < math.MinInt64-b {
		return math.MinInt64
	}
	return a + b
}
