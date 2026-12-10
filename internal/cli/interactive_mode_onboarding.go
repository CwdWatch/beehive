package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/csmoke66/beehive/internal/db"
)

func init() {
	db.Register(db.Migration{Area: "onboarding", Version: 1, SQL: `CREATE TABLE onboarding_state (id INTEGER PRIMARY KEY CHECK(id = 1), payload TEXT NOT NULL)`})
	db.RegisterImporter(db.Importer{Area: "onboarding", Run: importOnboarding})
}

type OnboardingState struct {
	Completed bool   `json:"completed"`
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model,omitempty"`
}

func LoadOnboardingState(agentDir string) OnboardingState {
	d, err := db.OpenHome(agentDir)
	if err != nil {
		return OnboardingState{}
	}
	var payload string
	if err := d.QueryRow(`SELECT payload FROM onboarding_state WHERE id = 1`).Scan(&payload); err != nil {
		return OnboardingState{}
	}
	var s OnboardingState
	_ = json.Unmarshal([]byte(payload), &s)
	return s
}

func SaveOnboardingState(agentDir string, s OnboardingState) error {
	d, err := db.OpenHome(agentDir)
	if err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = d.Exec(`INSERT INTO onboarding_state(id,payload) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET payload=excluded.payload`, string(b))
	return err
}

func importOnboarding(ctx context.Context, home string, d *db.DB) error {
	path := filepath.Join(home, "onboarding.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var s OnboardingState
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if err := d.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO onboarding_state(id,payload) VALUES(1,?)`, string(b))
		return err
	}); err != nil {
		return err
	}
	dest := db.LegacyDir(home, "onboarding")
	if err := os.MkdirAll(dest, 0700); err != nil {
		return err
	}
	return os.Rename(path, filepath.Join(dest, "onboarding.json"))
}
