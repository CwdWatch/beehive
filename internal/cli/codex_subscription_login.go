package cli

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/core"
)

const openAICodexProviderID = "openai-codex"
const codexLoginCancelled = "login cancelled"

type CodexCredentials struct {
	Access, Refresh, AccountID string
	Expires                    *int64
}
type CodexLoginUI interface {
	IsCancelled() bool
	OnAuth(url, instructions string)
	ManualCode(context.Context) (string, error)
	Prompt(context.Context, string) (string, error)
}

// PanelCodexLoginUI adapts the auth panel's browser and paste controls to the OAuth flow.
type PanelCodexLoginUI struct {
	Cancelled   func() bool
	AuthURL     func(url, instructions string)
	Paste       func(context.Context, string) (string, error)
	OpenBrowser func(string)
}

func (p *PanelCodexLoginUI) IsCancelled() bool { return p.Cancelled != nil && p.Cancelled() }
func (p *PanelCodexLoginUI) OnAuth(url, instructions string) {
	if p.AuthURL != nil {
		p.AuthURL(url, instructions)
	}
	if p.OpenBrowser != nil {
		p.OpenBrowser(url)
	}
}
func (p *PanelCodexLoginUI) ManualCode(ctx context.Context) (string, error) {
	if p.Paste == nil {
		return "", nil
	}
	return p.Paste(ctx, "Paste redirect URL below, or complete login in browser:")
}
func (p *PanelCodexLoginUI) Prompt(ctx context.Context, message string) (string, error) {
	if p.Paste == nil {
		return "", nil
	}
	return p.Paste(ctx, message)
}

type CodexOAuth interface {
	Login(context.Context, CodexLoginUI, string) (CodexCredentials, error)
}
type CodexCredentialStore interface {
	SetOAuth(provider string, credentials CodexCredentials) error
}
type ProviderAuthResult struct{ Kind, Message string }

type FileCodexCredentialStore struct{ storage *core.AuthStorage }

func NewFileCodexCredentialStore(agentDir string) *FileCodexCredentialStore {
	return &FileCodexCredentialStore{storage: core.NewFileAuthStorage(agentDir, core.NoOAuth{})}
}
func (s *FileCodexCredentialStore) SetOAuth(provider string, c CodexCredentials) error {
	refresh := c.Refresh
	account := c.AccountID
	s.storage.Set(provider, core.AuthCredential{Type: "oauth", Access: c.Access, Refresh: &refresh, Expires: func() int64 {
		if c.Expires == nil {
			return 0
		}
		return *c.Expires
	}(), AccountID: &account})
	if errs := s.storage.DrainErrors(); len(errs) > 0 {
		return fmt.Errorf("%s", errs[0])
	}
	return nil
}

func RunCodexSubscriptionLogin(ctx context.Context, agentDir, providerName string, oauth CodexOAuth, ui CodexLoginUI, store CodexCredentialStore) ProviderAuthResult {
	creds, err := oauth.Login(ctx, ui, "beehive")
	if err != nil {
		if err.Error() == codexLoginCancelled {
			return ProviderAuthResult{Kind: "cancelled"}
		}
		return ProviderAuthResult{Kind: "error", Message: fmt.Sprintf("Failed to login to %s: %v", providerName, err)}
	}
	if ui.IsCancelled() {
		return ProviderAuthResult{Kind: "cancelled"}
	}
	if err = store.SetOAuth(openAICodexProviderID, creds); err != nil {
		return ProviderAuthResult{Kind: "error", Message: fmt.Sprintf("Failed to login to %s: could not save the login: %v", providerName, err)}
	}
	return ProviderAuthResult{Kind: "status", Message: fmt.Sprintf("Logged in to %s. Credentials saved to %s", providerName, filepath.Join(agentDir, "auth.json"))}
}
