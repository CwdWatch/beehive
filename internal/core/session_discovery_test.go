package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

func TestSessionDiscoveryDistinguishesSelectorAndFileExtensions(t *testing.T) {
	dir := t.TempDir()
	data, err := json.Marshal(map[string]string{"id": "saved.jſonl", "timestamp": "t", "cwd": dir})
	if err != nil {
		t.Fatal(err)
	}
	seedDiscoveryHeader(t, dir, "saved.jſonl", string(data))
	for _, tc := range []struct {
		selector string
		want     ResolvedSession
	}{
		{"saved.jſonl", ResolvedSession{Kind: "Local", Path: "saved.jſonl"}},
		{"missing.JsOnL", ResolvedSession{Kind: "Path", Path: "missing.JsOnL"}},
		{".jsonl", ResolvedSession{Kind: "Path", Path: ".jsonl"}},
	} {
		if got, err := ResolveSessionPath(tc.selector, dir, dir); err != nil || got != tc.want {
			t.Errorf("resolve %q = %+v (%v), want %+v", tc.selector, got, err, tc.want)
		}
	}
}

func TestSessionDiscoveryKeepsParentComponentsInCWD(t *testing.T) {
	dir := t.TempDir()
	headerCWD := dir + "/child/../project"
	path := "saved"
	data, err := json.Marshal(map[string]string{"id": "saved", "timestamp": "t", "cwd": headerCWD})
	if err != nil {
		t.Fatal(err)
	}
	seedDiscoveryHeader(t, dir, "saved", string(data))
	cwd := filepath.Join(dir, "project")
	if got := FindMostRecentSessionForCWD(dir, cwd); got != nil {
		t.Fatalf("found local session %q for %q", *got, cwd)
	}
	want := ResolvedSession{Kind: "Global", Path: path, CWD: headerCWD}
	if got, err := ResolveSessionPath("saved", cwd, dir); err != nil || got != want {
		t.Fatalf("resolved %+v (%v), want %+v", got, err, want)
	}
	if got := FindMostRecentSessionForCWD(dir, dir+"//./child/../project/"); got == nil || *got != path {
		t.Fatalf("did not find session with equivalent directory spelling")
	}
}

func TestSavedSessionSelectorUsesUnicodeLowercase(t *testing.T) {
	dir := t.TempDir()
	path := "ΟΣ"
	data, err := json.Marshal(map[string]string{"id": "ΟΣ", "timestamp": "t", "cwd": dir})
	if err != nil {
		t.Fatal(err)
	}
	seedDiscoveryHeader(t, dir, "ΟΣ", string(data))
	want := ResolvedSession{Kind: "Local", Path: path}
	if got, err := ResolveSessionPath("ος", dir, dir); err != nil || got != want {
		t.Fatalf("resolved %+v (%v), want %+v", got, err, want)
	}
}

func TestSavedSessionSelectorSuggestsForMultibyteInput(t *testing.T) {
	dir := t.TempDir()
	data, err := json.Marshal(map[string]string{"id": "éa", "timestamp": "t", "cwd": dir})
	if err != nil {
		t.Fatal(err)
	}
	seedDiscoveryHeader(t, dir, "éa", string(data))
	_, err = ResolveSessionPath("éé", dir, dir)
	var miss *SessionSelectorError
	if !errors.As(err, &miss) || miss.Suggestion() != " Did you mean 'éa'?" {
		t.Fatalf("expected suggestion for the multibyte selector, got %+v", miss)
	}
}

func seedDiscoveryHeader(t *testing.T, home, id, header string) {
	t.Helper()
	store, err := TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(context.Background(), id, header); err != nil {
		t.Fatal(err)
	}
}
