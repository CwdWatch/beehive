package cli

import (
	"context"
	"github.com/csmoke66/beehive/internal/ai"
	"testing"
)

type webProviderTestCodexHTTP struct{}

func (webProviderTestCodexHTTP) PostForm(context.Context, string, string, uint64) (ai.CodexHttpResponse, error) {
	return ai.CodexHttpResponse{}, nil
}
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
