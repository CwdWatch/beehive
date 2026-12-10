package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/csmoke66/beehive/internal/db"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestLeaseOwnerRejectsMissingOrNullRequiredFields(t *testing.T) {
	for _, content := range []string{
		`{"version":1,"token":"token","sessionPath":"session","createdAt":"now"}`,
		`{"version":1,"token":"token","pid":null,"sessionPath":"session","createdAt":"now"}`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "owner.json"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if owner, err := readLeaseOwner(dir); err == nil {
			t.Fatalf("accepted corrupt owner %s: %#v", content, owner)
		}
	}
}

func TestRuntimeSessionLeaseExcludesSecondOwner(t *testing.T) {
	root := t.TempDir()
	session := filepath.Join(root, "nested", "session.jsonl")
	first, err := AcquireRuntimeSessionLease(session, root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = AcquireRuntimeSessionLease(session, root)
	var active *SessionAlreadyActiveError
	if !errors.As(err, &active) {
		t.Fatalf("expected active-owner error, got %v", err)
	}
	first.Release()
	second, err := AcquireRuntimeSessionLease(session, root)
	if err != nil {
		t.Fatal(err)
	}
	second.Release()
}

func TestLeaseImporterAndDeadOwnerTakeover(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "session-leases", "old.lock")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	session := filepath.Join(home, "session")
	owner := leaseOwner{Version: 1, Token: "old", PID: 0, SessionPath: session, CreatedAt: "now"}
	b, err := json.Marshal(owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "owner.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	d, err := db.OpenHome(home)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := importLegacyLeases(context.Background(), home, d); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := d.QueryRow(`SELECT count(*) FROM session_leases`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("count %d: %v", count, err)
	}
	if _, err := os.Stat(filepath.Join(db.LegacyDir(home, "leases"), "session-leases", "old.lock", "owner.json")); err != nil {
		t.Fatal(err)
	}
	lease, err := AcquireRuntimeSessionLease(session, home)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	if _, err := AcquireRuntimeSessionLease(session, home); err == nil {
		t.Fatal("second lease acquired")
	}
}

func TestLeaseConcurrentClaims(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "session")
	const n = 12
	results := make(chan *SessionLease, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease, err := AcquireRuntimeSessionLease(path, home)
			if err == nil {
				results <- lease
			} else {
				var active *SessionAlreadyActiveError
				if !errors.As(err, &active) {
					t.Errorf("claim: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	close(results)
	var leases []*SessionLease
	for lease := range results {
		leases = append(leases, lease)
	}
	if len(leases) != 1 {
		t.Fatalf("got %d owners", len(leases))
	}
	leases[0].Release()
}
