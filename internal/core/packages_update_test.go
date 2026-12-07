package core

import "testing"

func TestUpdatePackagesSuggestsConfiguredNpmSource(t *testing.T) {
	settings := settingsWithJSON(t, `{"packages":["npm:chalk"]}`, `{}`)
	manager := NewPackageManager(t.TempDir(), t.TempDir(), settings)
	err := manager.UpdatePackages("chalk")
	want := "No matching package found for chalk. Did you mean npm:chalk?"
	if err == nil || err.Error() != want {
		t.Fatalf("UpdatePackages error=%v, want %q", err, want)
	}
}

func TestUpdatePackagesIgnoresInertProjectSources(t *testing.T) {
	settings := settingsWithJSON(t, `{}`, `{"packages":["npm:chalk"]}`)
	manager := NewPackageManager(t.TempDir(), t.TempDir(), settings)
	err := manager.UpdatePackages("chalk")
	want := "No matching package found for chalk"
	if err == nil || err.Error() != want {
		t.Fatalf("UpdatePackages error=%v, want %q", err, want)
	}
}
