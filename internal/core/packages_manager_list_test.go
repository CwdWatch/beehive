package core

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestPackageListHidesInertProject(t *testing.T) {
	settings, _ := newInteractiveSettings(t, `{"packages":["./user"]}`, `{"packages":["./project",{"source":"./filtered","skills":["x"]}]}`)
	manager := NewPackageManager(t.TempDir(), t.TempDir(), settings)
	raw := []json.RawMessage{json.RawMessage(`"./project"`), json.RawMessage(`{"source":"./filtered","skills":["x"]}`)}
	if got := manager.PackagesForScope(Project); !reflect.DeepEqual(got, raw) {
		t.Fatalf("raw removal = %s, want %s", got, raw)
	}
	want := []ConfiguredPackage{{Source: "./user", Scope: User}}
	if got := manager.ListConfiguredPackages(); !reflect.DeepEqual(got, want) {
		t.Fatalf("list = %#v, want %#v", got, want)
	}
}
