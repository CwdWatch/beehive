package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestHarnessDBConcurrentUpdates(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "harness")
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := range 20 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, err := UpdateHarnessState(dir, HarnessScopeGlobal, func(s *HarnessState) bool {
				id := fmt.Sprint(i)
				s.Entries[RefinementKindMemory][id] = HarnessEntry{ID: id, Kind: RefinementKindMemory, Title: id, Content: "content", Path: "general", Reference: map[string]any{}, Arguments: map[string]any{}, Metadata: map[string]any{}}
				return true
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	state := LoadHarnessState(dir, HarnessScopeGlobal)
	if got := len(state.Entries[RefinementKindMemory]); got != 20 {
		t.Fatalf("got %d entries, want 20", got)
	}
}

func TestHarnessDBPreservesPayloadAndRollsBack(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harness")
	scope := HarnessScopeGlobal
	d, key, err := harnessStore(dir, scope)
	if err != nil {
		t.Fatal(err)
	}
	payload := `{"id":"m","kind":"memory","title":"before","content":"fact","path":"general","reference":{"number":18446744073709551615},"arguments":{},"metadata":{},"source":"test","created_at":"now","updated_at":"now","version":1,"plugin":{"value":"kept"}}`
	if _, err = d.Exec(`INSERT INTO harness_entries(scope,kind,id,payload) VALUES(?,?,?,?)`, key, "memory", "m", payload); err != nil {
		t.Fatal(err)
	}
	_, _, err = TryUpdateHarnessState(dir, scope, func(s *HarnessState) (bool, error) {
		e := s.Entries[RefinementKindMemory]["m"]
		e.Title = "discard"
		s.Entries[RefinementKindMemory]["m"] = e
		return true, errors.New("reject")
	})
	if err == nil {
		t.Fatal("expected rejected update")
	}
	_, _, err = UpdateHarnessState(dir, scope, func(s *HarnessState) bool {
		e := s.Entries[RefinementKindMemory]["m"]
		if e.Title != "before" {
			t.Fatalf("aborted update persisted: %s", e.Title)
		}
		e.Title = "after"
		s.Entries[RefinementKindMemory]["m"] = e
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	if err = d.QueryRow(`SELECT payload FROM harness_entries WHERE scope=? AND id='m'`, key).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var obj map[string]json.RawMessage
	if err = json.Unmarshal([]byte(stored), &obj); err != nil {
		t.Fatal(err)
	}
	if string(obj["plugin"]) != `{"value":"kept"}` || !strings.Contains(string(obj["reference"]), "18446744073709551615") {
		t.Fatalf("payload data lost: %s", stored)
	}
}
