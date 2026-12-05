package cli

import (
	"context"
	"github.com/csmoke66/beehive/internal/ai"
)

type panelCodexOAuth struct{ http ai.CodexHttp }

func (o panelCodexOAuth) Login(ctx context.Context, ui CodexLoginUI, originator string) (CodexCredentials, error) {
	c, err := ai.LoginOpenAICodex(ctx, o.http, codexOAuthUI{ui: ui, ctx: ctx}, originator)
	if err != nil {
		return CodexCredentials{}, err
	}
	expires := c.Expires
	return CodexCredentials{Access: c.Access, Refresh: c.Refresh, AccountID: c.AccountID, Expires: &expires}, nil
}

type codexOAuthUI struct {
	ui  CodexLoginUI
	ctx context.Context
}

func (u codexOAuthUI) OnAuth(url string, instructions *string) {
	text := ""
	if instructions != nil {
		text = *instructions
	}
	u.ui.OnAuth(url, text)
}
func (codexOAuthUI) OnProgress(string)   {}
func (u codexOAuthUI) IsCancelled() bool { return u.ui.IsCancelled() }
func (u codexOAuthUI) ManualCodeInput() <-chan *string {
	c := make(chan *string, 1)
	go func() {
		v, e := u.ui.ManualCode(u.ctx)
		if e != nil {
			c <- nil
		} else {
			c <- &v
		}
		close(c)
	}()
	return c
}
func (u codexOAuthUI) Prompt(p ai.OAuthPrompt) <-chan *string {
	c := make(chan *string, 1)
	go func() {
		v, e := u.ui.Prompt(u.ctx, p.Message)
		if e != nil {
			c <- nil
		} else {
			c <- &v
		}
		close(c)
	}()
	return c
}

func RunWebProviderLogin(ctx context.Context, agentDir, name, provider string, panel *PanelSubscriptionLoginUI, codexUI CodexLoginUI) ProviderAuthResult {
	switch provider {
	case "anthropic":
		return RunAnthropicSubscriptionLogin(ctx, agentDir, name, ai.NewHTTPClient(), panel)
	case "github-copilot":
		return RunGitHubCopilotSubscriptionLogin(ctx, agentDir, name, ai.NewReqwestProviderHttp(), panel)
	case "xai":
		return RunXaiSubscriptionLogin(ctx, agentDir, name, ai.NewReqwestProviderHttp(), panel)
	case openAICodexProviderID:
		return RunCodexSubscriptionLogin(ctx, agentDir, name, panelCodexOAuth{ai.NewReqwestCodexHttp()}, codexUI, NewFileCodexCredentialStore(agentDir))
	default:
		return ProviderAuthResult{Kind: "error", Message: "OAuth login for this provider is unavailable in the Go host."}
	}
}
