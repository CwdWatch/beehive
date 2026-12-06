package telemetry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestInstallIDConcurrentCreationConvergesAndRepairsInvalidState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, stateFile)
	if err := os.WriteFile(path, []byte(`{"version":2,"installationId":"550e8400-e29b-41d4-a716-446655440000"}`), 0600); err != nil {
		t.Fatal(err)
	}
	const callers = 12
	ids := make([]string, callers)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id, err := InstallID(dir)
			if err != nil {
				t.Errorf("InstallID: %v", err)
				return
			}
			ids[i] = id
		}(i)
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatalf("callers did not converge: %q", ids)
		}
	}
	if !validUUID(ids[0]) {
		t.Fatalf("invalid generated UUID %q", ids[0])
	}
	var state installState
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &state); err != nil {
		t.Fatal(err)
	}
	if state != (installState{Version: stateVersion, InstallationID: ids[0]}) {
		t.Fatalf("stored state = %+v", state)
	}
}

func TestExistingInstallIDPreservesRustAcceptedVersionNibble(t *testing.T) {
	dir := t.TempDir()
	const id = "550e8400-e29b-A1d4-a716-446655440000"
	if err := os.WriteFile(filepath.Join(dir, stateFile), []byte(`{"version":1,"installationId":"`+id+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := ExistingInstallID(dir); got != id {
		t.Fatalf("ExistingInstallID = %q, want %q", got, id)
	}
}

func TestExistingInstallIDUsesStrictStateFields(t *testing.T) {
	const id = "550e8400-e29b-41d4-a716-446655440000"
	cases := []struct {
		name, state, want string
	}{
		{"valid with unknown fields", `{"version":1,"installationId":"` + id + `","extra":true}`, id},
		{"wrong case", `{"Version":1,"installationId":"` + id + `"}`, ""},
		{"duplicate version", `{"version":2,"version":1,"installationId":"` + id + `"}`, ""},
		{"duplicate id", `{"version":1,"installationId":"bad","installationId":"` + id + `"}`, ""},
		{"trailing value", `{"version":1,"installationId":"` + id + `"} {}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, stateFile), []byte(tc.state), 0600); err != nil {
				t.Fatal(err)
			}
			if got := ExistingInstallID(dir); got != tc.want {
				t.Fatalf("ExistingInstallID = %q, want %q", got, tc.want)
			}
		})
	}
}
