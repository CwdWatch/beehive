package cli

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestTerminalMcpAuthAPIKeyStoresRuntimeCredential(t *testing.T) {
	dir := t.TempDir()
	auth := NewTerminalMcpAuth(dir)
	auth.PastePrompt = func(_ context.Context, prompt string, masked, _ bool) (string, error) {
		if prompt != "Paste the API key for Serper (web search):" || !masked {
			t.Fatalf("unexpected prompt: %q masked=%t", prompt, masked)
		}
		return "secret", nil
	}
	status, err := auth.APIKey(context.Background(), "serper")
	if err != nil {
		t.Fatal(err)
	}
	if status != "Saved API key for Serper (web search). Its skill activates in new sessions (/new)." {
		t.Fatalf("status=%q", status)
	}
	store := core.NewFileAuthStorage(dir, core.NoOAuth{})
	credential, ok := store.GetAll().Credential("serper")
	if !ok || credential.Type != "api_key" || credential.Key != "secret" {
		t.Fatalf("credential=%+v ok=%t", credential, ok)
	}
}

func TestTerminalMcpAuthLogoutAndCredentialErrors(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	auth := NewTerminalMcpAuth(dir)
	status, err := auth.Logout("linear")
	if err != nil || status != "linear is not connected." {
		t.Fatalf("status=%q err=%v", status, err)
	}
	store := core.NewFileAuthStorage(dir, core.NoOAuth{})
	store.Set("mcp:linear", core.AuthCredential{Type: "oauth", Access: "token"})
	if errs := store.DrainErrors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	status, err = auth.Logout("linear")
	if err != nil || status != "Disconnected linear. Its skill deactivates in new sessions (/new)." {
		t.Fatalf("status=%q err=%v", status, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "auth.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.APIKey(context.Background(), "nope"); err == nil || err.Error() != "nope is not a known api-key credential." {
		t.Fatalf("unknown credential error=%v", err)
	}
}

func TestTerminalMcpAuthCancelledAPIKeyDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	auth := NewTerminalMcpAuth(dir)
	auth.PastePrompt = func(context.Context, string, bool, bool) (string, error) { return "", context.Canceled }
	if _, err := auth.APIKey(context.Background(), "serper"); err == nil || err.Error() != "Paste cancelled" {
		t.Fatalf("error=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "auth.json")); !os.IsNotExist(err) {
		t.Fatalf("auth file unexpectedly written: %v", err)
	}
}

type mcpOAuthTestHTTP map[string]core.OAuthHttpResponse

func (h mcpOAuthTestHTTP) Request(_ context.Context, req core.OAuthHttpRequest) (core.OAuthHttpResponse, error) {
	response, ok := h[req.URL]
	if !ok {
		return core.OAuthHttpResponse{}, fmt.Errorf("unexpected request: %s", req.URL)
	}
	return response, nil
}

func TestTerminalMcpAuthLoginUsesOAuthAndPersistsEndpointBoundCredential(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	settings := `{"mcpServers":{"fixture":{"type":"http","url":"https://fixture.example/mcp","oauth":true}}}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	entry := func(status uint16, body string) core.OAuthHttpResponse {
		return core.OAuthHttpResponse{Status: status, Headers: [][2]string{{"content-type", "application/json"}}, Body: body}
	}
	http := mcpOAuthTestHTTP{
		"https://fixture.example/mcp":                                      entry(404, ""),
		"https://fixture.example/.well-known/oauth-protected-resource/mcp": entry(404, ""),
		"https://fixture.example/.well-known/oauth-authorization-server":   entry(200, `{"issuer":"https://fixture.example","authorization_endpoint":"https://fixture.example/authorize","token_endpoint":"https://fixture.example/token","registration_endpoint":"https://fixture.example/register"}`),
		"https://fixture.example/register":                                 entry(200, `{"client_id":"fixture-client"}`),
		"https://fixture.example/token":                                    entry(200, `{"access_token":"fixture-access","refresh_token":"fixture-refresh","expires_in":3600}`),
	}
	auth := NewTerminalMcpAuth(dir)
	auth.HTTP = http
	auth.OpenBrowser = func(string) {}
	var authorizationURL string
	auth.AuthURL = func(url string, _ *string) { authorizationURL = url }
	auth.PastePrompt = func(_ context.Context, prompt string, _, _ bool) (string, error) {
		parsed, err := url.Parse(authorizationURL)
		if err != nil {
			return "", err
		}
		query := parsed.Query()
		return query.Get("redirect_uri") + "?code=the-code&state=" + query.Get("state"), nil
	}
	status, err := auth.Login(context.Background(), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if status != "Connected fixture. Its skill activates in new sessions (/new)." {
		t.Fatalf("status=%q", status)
	}
	store := core.NewFileAuthStorage(dir, core.NoOAuth{})
	credential, ok := store.GetAll().Credential("mcp:fixture")
	if !ok || credential.Type != "oauth" || credential.Access != "fixture-access" || credential.Endpoint == nil || *credential.Endpoint != "https://fixture.example/mcp" || credential.TokenEndpoint == nil || *credential.TokenEndpoint != "https://fixture.example/token" {
		t.Fatalf("credential=%+v ok=%t", credential, ok)
	}
}
