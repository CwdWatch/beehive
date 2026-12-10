package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/db"
)

func TestOnboardingDatabaseAndImport(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "onboarding.json")
	if err := os.WriteFile(path, []byte(`{"completed":true,"provider":"a"}`), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := importOnboarding(context.Background(), home, d); err != nil {
			t.Fatal(err)
		}
	}
	var payload string
	if err := d.QueryRow(`SELECT payload FROM onboarding_state WHERE id = 1`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var got OnboardingState
	if err := json.Unmarshal([]byte(payload), &got); err != nil {
		t.Fatal(err)
	}
	if want := (OnboardingState{Completed: true, Provider: "a"}); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if _, err := os.Stat(filepath.Join(db.LegacyDir(home, "onboarding"), "onboarding.json")); err != nil {
		t.Fatal(err)
	}
}
