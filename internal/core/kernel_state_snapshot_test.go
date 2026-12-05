package core

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSnapshotStringArrayIgnoresNonStrings(t *testing.T) {
	fields := json.RawMessage(`{"restored":["a",null,42,"",false,"b"]}`)
	if got, want := asStringArray(fields, "restored"), []string{"a", "", "b"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("restored names = %#v, want %#v", got, want)
	}
}

func TestKernelStatePathsMatchLayout(t *testing.T) {
	dir := t.TempDir()
	if got, want := SnapshotPathIn(dir), filepath.Join(dir, "kernel-state.dill"); got != want {
		t.Fatalf("snapshot path %q, want %q", got, want)
	}
	if got, want := ManifestPathIn(dir), filepath.Join(dir, "kernel-state.json"); got != want {
		t.Fatalf("manifest path %q, want %q", got, want)
	}
}
