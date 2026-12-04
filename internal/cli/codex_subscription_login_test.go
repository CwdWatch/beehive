package cli

import (
	"context"
	"errors"
	"testing"
)

type scriptedCodexOAuth struct {
	result CodexCredentials
	err    error
}

func (s scriptedCodexOAuth) Login(context.Context, CodexLoginUI, string) (CodexCredentials, error) {
	return s.result, s.err
}

type scriptedCodexUI struct{ cancelled bool }

func (s scriptedCodexUI) IsCancelled() bool                            { return s.cancelled }
func (scriptedCodexUI) OnAuth(string, string)                          {}
func (scriptedCodexUI) ManualCode(context.Context) (string, error)     { return "", nil }
func (scriptedCodexUI) Prompt(context.Context, string) (string, error) { return "", nil }

type scriptedCodexStore struct {
	provider   string
	credential CodexCredentials
	err        error
}

func (s *scriptedCodexStore) SetOAuth(provider string, c CodexCredentials) error {
	s.provider = provider
	s.credential = c
	return s.err
}
func TestCodexLoginPersistsOnlyAfterUIRemainsOpen(t *testing.T) {
	creds := CodexCredentials{Access: "a", Refresh: "r", AccountID: "acct"}
	store := &scriptedCodexStore{}
	ui := scriptedCodexUI{}
	got := RunCodexSubscriptionLogin(context.Background(), "/agent", "Codex", scriptedCodexOAuth{result: creds}, ui, store)
	if got.Kind != "status" || store.provider != openAICodexProviderID || store.credential != creds {
		t.Fatalf("result=%#v store=%#v", got, store)
	}
	cancelled := RunCodexSubscriptionLogin(context.Background(), "/agent", "Codex", scriptedCodexOAuth{result: creds}, scriptedCodexUI{cancelled: true}, store)
	if cancelled.Kind != "cancelled" || store.credential != creds {
		t.Fatalf("cancelled result=%#v store=%#v", cancelled, store)
	}
}
func TestCodexLoginClassifiesCancellationAndSaveErrors(t *testing.T) {
	store := &scriptedCodexStore{err: errors.New("disk full")}
	ui := scriptedCodexUI{}
	got := RunCodexSubscriptionLogin(context.Background(), "/agent", "Codex", scriptedCodexOAuth{err: errors.New(codexLoginCancelled)}, ui, store)
	if got.Kind != "cancelled" {
		t.Fatalf("got %#v", got)
	}
	got = RunCodexSubscriptionLogin(context.Background(), "/agent", "Codex", scriptedCodexOAuth{result: CodexCredentials{}}, ui, store)
	if got.Kind != "error" || got.Message != "Failed to login to Codex: could not save the login: disk full" {
		t.Fatalf("got %#v", got)
	}
}
