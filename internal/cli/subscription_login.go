package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/core"
)

const (
	subscriptionLoginCancelled    = ai.LoginCancelled
	subscriptionManualInputPrompt = "Paste redirect URL below, or complete login in browser:"
	copilotWaiting                = "Waiting for browser authentication..."
	anthropicProviderID           = "anthropic"
	githubCopilotProviderID       = "github-copilot"
	xaiProviderID                 = "xai"
)

type SubscriptionLoginUI interface {
	ai.OAuthLoginUi
}

// PanelSubscriptionLoginUI connects the subscription OAuth callbacks to an inline auth surface.
type PanelSubscriptionLoginUI struct {
	Cancelled   func() bool
	AuthURL     func(url string, instructions *string)
	Progress    func(string)
	Waiting     func(string)
	PastePrompt func(context.Context, string, bool, bool) (string, error)
	OpenBrowser func(string)
	ProviderID  string
	Context     context.Context
}

func (p *PanelSubscriptionLoginUI) IsCancelled() bool { return p.Cancelled != nil && p.Cancelled() }
func (p *PanelSubscriptionLoginUI) OnAuth(url string, instructions *string) {
	if p.AuthURL != nil {
		p.AuthURL(url, instructions)
	}
	if p.OpenBrowser != nil {
		p.OpenBrowser(url)
	}
	if p.ProviderID == githubCopilotProviderID && p.Waiting != nil {
		p.Waiting(copilotWaiting)
	}
}
func (p *PanelSubscriptionLoginUI) OnProgress(message string) {
	if p.Progress != nil {
		p.Progress(message)
	}
}
func (p *PanelSubscriptionLoginUI) ManualCodeInput() <-chan *string {
	if p.PastePrompt == nil {
		return nil
	}
	ch := make(chan *string, 1)
	go func() {
		defer close(ch)
		v, e := p.PastePrompt(p.context(), subscriptionManualInputPrompt, false, true)
		if e == nil {
			ch <- &v
		} else if !errors.Is(e, context.Canceled) {
			ch <- nil
		} else {
			ch <- nil
		}
	}()
	return ch
}
func (p *PanelSubscriptionLoginUI) Prompt(prompt ai.OAuthPrompt) <-chan *string {
	if p.PastePrompt == nil {
		return nil
	}
	ch := make(chan *string, 1)
	go func() {
		defer close(ch)
		v, e := p.PastePrompt(p.context(), prompt.Message, prompt.AllowEmpty, false)
		if e == nil {
			ch <- &v
		} else {
			ch <- nil
		}
	}()
	return ch
}
func (p *PanelSubscriptionLoginUI) context() context.Context {
	if p.Context != nil {
		return p.Context
	}
	return context.Background()
}

type subscriptionCredentialStore interface {
	SetOAuth(string, string, string, int64, *string) error
}
type fileSubscriptionCredentialStore struct{ storage *core.AuthStorage }

func NewFileSubscriptionCredentialStore(agentDir string) *fileSubscriptionCredentialStore {
	return &fileSubscriptionCredentialStore{core.NewFileAuthStorage(agentDir, core.NoOAuth{})}
}
func (s *fileSubscriptionCredentialStore) SetOAuth(provider, access, refresh string, expires int64, enterprise *string) error {
	s.storage.Set(provider, core.AuthCredential{Type: "oauth", Access: access, Refresh: &refresh, Expires: expires, EnterpriseURL: enterprise})
	if errs := s.storage.DrainErrors(); len(errs) > 0 {
		return errors.New(errs[0])
	}
	return nil
}

type ProviderAuthResult struct{ Kind, Message string }

func subscriptionStatus(agentDir, providerName string) ProviderAuthResult {
	return ProviderAuthResult{Kind: "status", Message: fmt.Sprintf("Logged in to %s. Credentials saved to %s", providerName, filepath.Join(agentDir, "auth.json"))}
}
func subscriptionOutcome(agentDir, providerName, provider string, access, refresh string, expires int64, enterprise *string) ProviderAuthResult {
	store := NewFileSubscriptionCredentialStore(agentDir)
	if err := store.SetOAuth(provider, access, refresh, expires, enterprise); err != nil {
		return ProviderAuthResult{Kind: "error", Message: fmt.Sprintf("Failed to login to %s: could not save the login: %v", providerName, err)}
	}
	return subscriptionStatus(agentDir, providerName)
}
func RunAnthropicSubscriptionLogin(ctx context.Context, agentDir, providerName string, client *http.Client, ui SubscriptionLoginUI) ProviderAuthResult {
	c, err := ai.LoginAnthropic(ctx, client, ui)
	if err != nil {
		if err.Error() == subscriptionLoginCancelled {
			return ProviderAuthResult{Kind: "cancelled"}
		}
		return ProviderAuthResult{Kind: "error", Message: fmt.Sprintf("Failed to login to %s: %v", providerName, err)}
	}
	if ui.IsCancelled() {
		return ProviderAuthResult{Kind: "cancelled"}
	}
	return subscriptionOutcome(agentDir, providerName, anthropicProviderID, c.Access, c.Refresh, c.Expires, nil)
}
func RunGitHubCopilotSubscriptionLogin(ctx context.Context, agentDir, providerName string, httpClient ai.ProviderHttp, ui SubscriptionLoginUI) ProviderAuthResult {
	c, err := ai.LoginGitHubCopilot(ctx, httpClient, ui)
	if err != nil {
		if err.Error() == subscriptionLoginCancelled {
			return ProviderAuthResult{Kind: "cancelled"}
		}
		return ProviderAuthResult{Kind: "error", Message: fmt.Sprintf("Failed to login to %s: %v", providerName, err)}
	}
	if ui.IsCancelled() {
		return ProviderAuthResult{Kind: "cancelled"}
	}
	return subscriptionOutcome(agentDir, providerName, githubCopilotProviderID, c.Access, c.Refresh, c.Expires, c.EnterpriseURL)
}
func RunXaiSubscriptionLogin(ctx context.Context, agentDir, providerName string, httpClient ai.ProviderHttp, ui SubscriptionLoginUI) ProviderAuthResult {
	c, err := ai.LoginXai(ctx, httpClient, ui)
	if err != nil {
		if err.Error() == subscriptionLoginCancelled {
			return ProviderAuthResult{Kind: "cancelled"}
		}
		return ProviderAuthResult{Kind: "error", Message: fmt.Sprintf("Failed to login to %s: %v", providerName, err)}
	}
	if ui.IsCancelled() {
		return ProviderAuthResult{Kind: "cancelled"}
	}
	return subscriptionOutcome(agentDir, providerName, xaiProviderID, c.Access, c.Refresh, c.Expires, nil)
}
