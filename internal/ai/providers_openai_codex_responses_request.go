package ai

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"
)

const DefaultCodexBaseURL = "https://chatgpt.com/backend-api"
const JWTClaimPath = "https://api.openai.com/auth"
const OpenAIBetaResponsesWebsockets = "responses_websockets=2026-02-06"

func ResolveCodexURL(baseURL string) string {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		raw = DefaultCodexBaseURL
	}
	normalized := strings.TrimRight(raw, "/")
	if strings.HasSuffix(normalized, "/codex/responses") {
		return normalized
	}
	if strings.HasSuffix(normalized, "/codex") {
		return normalized + "/responses"
	}
	return normalized + "/codex/responses"
}
func ResolveCodexWebsocketURL(baseURL string) string {
	return strings.Replace(strings.Replace(ResolveCodexURL(baseURL), "https://", "wss://", 1), "http://", "ws://", 1)
}
func ExtractAccountID(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("Invalid token")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("Invalid token")
	}
	var claims map[string]json.RawMessage
	if json.Unmarshal(payload, &claims) != nil {
		return "", fmt.Errorf("Invalid token")
	}
	var auth map[string]json.RawMessage
	if json.Unmarshal(claims[JWTClaimPath], &auth) != nil {
		return "", fmt.Errorf("No account ID in token")
	}
	var account string
	if json.Unmarshal(auth["chatgpt_account_id"], &account) != nil {
		return "", fmt.Errorf("No account ID in token")
	}
	return account, nil
}
func CreateCodexRequestID() string {
	return fmt.Sprintf("codex_%d_%s", time.Now().UnixMilli(), ShortHash(fmt.Sprint(os.Getpid()))[:8])
}

type Header = [2]string

func codexPlatformUserAgent(goos, goarch string) string {
	switch goos {
	case "darwin":
		goos = "macos"
	case "wasip1":
		goos = "wasi"
	}
	switch goarch {
	case "386":
		goarch = "x86"
	case "amd64":
		goarch = "x86_64"
	case "arm64":
		goarch = "aarch64"
	case "ppc64":
		goarch = "powerpc64"
	case "ppc64le":
		goarch = "powerpc64le"
	case "mipsle":
		goarch = "mipsel"
	case "mips64le":
		goarch = "mips64el"
	case "wasm":
		goarch = "wasm32"
	case "loong64":
		goarch = "loongarch64"
	}
	return fmt.Sprintf("beehive (%s; %s)", goos, goarch)
}

func setCodexHeader(headers *[]Header, name, value string) {
	out := (*headers)[:0]
	for _, h := range *headers {
		if !strings.EqualFold(h[0], name) {
			out = append(out, h)
		}
	}
	*headers = append(out, Header{name, value})
}
func BuildSSEHeaders(modelHeaders, additionalHeaders map[string]string, accountID, token string, sessionID *string) []Header {
	var h []Header
	for k, v := range modelHeaders {
		setCodexHeader(&h, k, v)
	}
	for k, v := range additionalHeaders {
		setCodexHeader(&h, k, v)
	}
	for _, x := range [][2]string{{"Authorization", "Bearer " + token}, {"chatgpt-account-id", accountID}, {"originator", "beehive"}, {"User-Agent", codexPlatformUserAgent(runtime.GOOS, runtime.GOARCH)}, {"OpenAI-Beta", "responses=experimental"}, {"accept", "text/event-stream"}, {"content-type", "application/json"}} {
		setCodexHeader(&h, x[0], x[1])
	}
	if sessionID != nil {
		setCodexHeader(&h, "session_id", *sessionID)
		setCodexHeader(&h, "x-client-request-id", *sessionID)
	}
	return h
}
func BuildWebsocketHeaders(modelHeaders, additionalHeaders map[string]string, accountID, token, requestID string) []Header {
	var h []Header
	for k, v := range modelHeaders {
		setCodexHeader(&h, k, v)
	}
	for k, v := range additionalHeaders {
		setCodexHeader(&h, k, v)
	}
	for _, x := range [][2]string{{"Authorization", "Bearer " + token}, {"chatgpt-account-id", accountID}, {"originator", "beehive"}, {"User-Agent", codexPlatformUserAgent(runtime.GOOS, runtime.GOARCH)}, {"OpenAI-Beta", OpenAIBetaResponsesWebsockets}, {"x-client-request-id", requestID}, {"session_id", requestID}} {
		setCodexHeader(&h, x[0], x[1])
	}
	return h
}
