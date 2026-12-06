package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBootstrapVersionRoundTripAndRejectOldSchema(t *testing.T) {
	venv := t.TempDir()
	if e := WriteBootstrapVersion(venv, "sha256:source", nil); e != nil {
		t.Fatal(e)
	}
	version := ReadBootstrapVersion(venv)
	if !BootstrapVersionCurrent(version, "sha256:source", nil) {
		t.Fatalf("version not current: %#v", version)
	}
	path := filepath.Join(venv, bootstrapVersionFile)
	if e := os.WriteFile(path, []byte(`{"schema":9,"runtime":"sha256:source","snapshot":"dill"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if BootstrapVersionCurrent(ReadBootstrapVersion(venv), "sha256:source", nil) {
		t.Fatal("old schema accepted")
	}
}

func TestBootstrapVersionOptionalMetadataCodec(t *testing.T) {
	venv := t.TempDir()
	if err := WriteBootstrapVersion(venv, "runtime", nil); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(venv, bootstrapVersionFile))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["python_skills"]) != "[]" {
		t.Fatalf("empty skills not preserved: %s", b)
	}
	for _, input := range []string{
		`{"schema":10,"python_skills":[{}]}`,
		`{"schema":10,"python_skills":[{"import_name":null,"package_path":"p","pyproject_path":"p","pyproject_hash":"h"}]}`,
		`{"schema":10,"extra_uv_args":[null]}`,
		`{"Schema":10}`,
	} {
		if got := parseBootstrapVersion([]byte(input)); got != nil {
			t.Errorf("accepted %s", input)
		}
	}
	v := parseBootstrapVersion([]byte(`{"schema":10,"extra_uv_args":[],"python_skills":[]}`))
	if v == nil {
		t.Fatal("empty arrays rejected")
	}
	encoded, err := json.Marshal(v)
	if err != nil || !strings.Contains(string(encoded), `"extra_uv_args":[]`) || !strings.Contains(string(encoded), `"python_skills":[]`) {
		t.Fatalf("empty arrays lost: %s, %v", encoded, err)
	}
}
