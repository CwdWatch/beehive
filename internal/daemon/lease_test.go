package daemon

import (
	"errors"
	"os"
	"path/filepath"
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
	if _, err = os.Stat(filepath.Join(root, "session-leases")); err != nil {
		t.Fatal(err)
	}
}
