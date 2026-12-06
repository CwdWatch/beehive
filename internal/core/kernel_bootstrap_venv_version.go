package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"unicode/utf8"
)

const BootstrapSchema uint64 = 10
const StateSnapshotRequirement = "dill"
const bootstrapVersionFile = ".bootstrap-version"

type BootstrapPythonSkill struct {
	ImportName    string `json:"import_name"`
	PackagePath   string `json:"package_path"`
	PyprojectPath string `json:"pyproject_path"`
	PyprojectHash string `json:"pyproject_hash"`
}
type BootstrapVersion struct {
	Schema       uint64                 `json:"schema"`
	Runtime      *string                `json:"runtime,omitempty"`
	Snapshot     *string                `json:"snapshot,omitempty"`
	ExtraUVArgs  []string               `json:"extra_uv_args,omitempty"`
	PythonSkills []BootstrapPythonSkill `json:"python_skills,omitempty"`
}

func (v BootstrapVersion) MarshalJSON() ([]byte, error) {
	var args *[]string
	var skills *[]BootstrapPythonSkill
	if v.ExtraUVArgs != nil {
		args = &v.ExtraUVArgs
	}
	if v.PythonSkills != nil {
		skills = &v.PythonSkills
	}
	return json.Marshal(struct {
		Schema       uint64                  `json:"schema"`
		Runtime      *string                 `json:"runtime,omitempty"`
		Snapshot     *string                 `json:"snapshot,omitempty"`
		ExtraUVArgs  *[]string               `json:"extra_uv_args,omitempty"`
		PythonSkills *[]BootstrapPythonSkill `json:"python_skills,omitempty"`
	}{v.Schema, v.Runtime, v.Snapshot, args, skills})
}

func parseBootstrapVersion(b []byte) *BootstrapVersion {
	if !utf8.Valid(b) {
		return nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(b, &obj) != nil || obj == nil {
		return nil
	}
	for key := range obj {
		switch key {
		case "schema", "runtime", "snapshot", "extra_uv_args", "python_skills":
		default:
			delete(obj, key)
		}
	}
	canonical, err := json.Marshal(obj)
	if err != nil {
		return nil
	}
	var v BootstrapVersion
	if json.Unmarshal(canonical, &v) != nil || v.Schema == 0 {
		return nil
	}
	for _, key := range []string{"extra_uv_args", "python_skills"} {
		raw := obj[key]
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var entries []json.RawMessage
		if json.Unmarshal(raw, &entries) != nil || entries == nil {
			return nil
		}
		for _, entry := range entries {
			if key == "extra_uv_args" {
				var value *string
				if json.Unmarshal(entry, &value) != nil || value == nil {
					return nil
				}
			} else {
				var skill map[string]json.RawMessage
				if json.Unmarshal(entry, &skill) != nil || skill == nil {
					return nil
				}
				for _, field := range []string{"import_name", "package_path", "pyproject_path", "pyproject_hash"} {
					var value *string
					if json.Unmarshal(skill[field], &value) != nil || value == nil {
						return nil
					}
				}
			}
		}
	}
	return &v
}

func ReadBootstrapVersion(venv string) *BootstrapVersion {
	b, e := os.ReadFile(filepath.Join(venv, bootstrapVersionFile))
	if e != nil {
		return nil
	}
	return parseBootstrapVersion(b)
}
func bootstrapSkillKey(s BootstrapPythonSkill) string { return s.ImportName + "\x00" + s.PackagePath }
func RecordedSkillsCover(recorded, current []BootstrapPythonSkill) bool {
	if len(current) == 0 {
		return true
	}
	for _, s := range current {
		found := false
		for _, r := range recorded {
			if bootstrapSkillKey(s) == bootstrapSkillKey(r) && s.PyprojectPath == r.PyprojectPath && s.PyprojectHash == r.PyprojectHash {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
func BootstrapBaseVersionCurrent(v *BootstrapVersion, runtimeIdentity string) bool {
	if v == nil || v.Schema != BootstrapSchema || v.Runtime == nil || *v.Runtime != runtimeIdentity || v.Snapshot == nil || *v.Snapshot != StateSnapshotRequirement {
		return false
	}
	return reflect.DeepEqual(v.ExtraUVArgs, DefaultRLMExtraUVArgs())
}
func BootstrapVersionCurrent(v *BootstrapVersion, runtimeIdentity string, skills []BootstrapPythonSkill) bool {
	return BootstrapBaseVersionCurrent(v, runtimeIdentity) && RecordedSkillsCover(v.PythonSkills, skills)
}
func WriteBootstrapVersion(venv, runtimeIdentity string, skills []BootstrapPythonSkill) error {
	snap := "dill"
	runtime := runtimeIdentity
	if skills == nil {
		skills = []BootstrapPythonSkill{}
	}
	v := BootstrapVersion{Schema: BootstrapSchema, Runtime: &runtime, Snapshot: &snap, ExtraUVArgs: DefaultRLMExtraUVArgs(), PythonSkills: skills}
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return os.WriteFile(filepath.Join(venv, bootstrapVersionFile), append(b, '\n'), 0600)
}
func ReadBootstrapVersionRaw(venv string) (*BootstrapVersion, string) {
	b, e := os.ReadFile(filepath.Join(venv, bootstrapVersionFile))
	if e != nil {
		return nil, ""
	}
	raw := string(b)
	return parseBootstrapVersion(b), raw
}
