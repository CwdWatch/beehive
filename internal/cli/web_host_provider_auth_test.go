package cli

import (
	"context"
	"github.com/csmoke66/beehive/internal/ai"
	"testing"
)

func TestWebProviderLoginRejectsUnknownProvider(t *testing.T) {
	got := RunWebProviderLogin(context.Background(), t.TempDir(), "provider", "unknown", nil, nil)
	if got.Kind != "error" {
		t.Fatalf("got %#v", got)
	}
}
func TestPanelCodexOAuthExposesSharedOAuthUI(t *testing.T) {
	if _, ok := any(codexOAuthUI{ui: &scriptedCodexUI{}}).(ai.OAuthLoginUi); !ok {
		t.Fatal("adapter does not implement shared OAuth UI")
	}
}

type webProviderContextKey struct{}

type contextAwareCodexLoginUI struct {
	seen chan context.Context
}

func (u *contextAwareCodexLoginUI) IsCancelled() bool     { return false }
func (u *contextAwareCodexLoginUI) OnAuth(string, string) {}
func (u *contextAwareCodexLoginUI) ManualCode(ctx context.Context) (string, error) {
	u.seen <- ctx
	return "code", nil
}
func (u *contextAwareCodexLoginUI) Prompt(ctx context.Context, _ string) (string, error) {
	u.seen <- ctx
	return "value", nil
}

func TestCodexOAuthUIPassesFlowContext(t *testing.T) {
	ctx := context.WithValue(context.Background(), webProviderContextKey{}, "flow")
	ui := &contextAwareCodexLoginUI{seen: make(chan context.Context, 2)}
	adapter := codexOAuthUI{ui: ui, ctx: ctx}
	if code := <-adapter.ManualCodeInput(); code == nil || *code != "code" {
		t.Fatalf("manual code = %v", code)
	}
	if got := <-ui.seen; got.Value(webProviderContextKey{}) != "flow" {
		t.Fatal("manual code did not receive flow context")
	}
	if value := <-adapter.Prompt(ai.OAuthPrompt{Message: "confirmation"}); value == nil || *value != "value" {
		t.Fatalf("prompt value = %v", value)
	}
	if got := <-ui.seen; got.Value(webProviderContextKey{}) != "flow" {
		t.Fatal("prompt did not receive flow context")
	}
}
