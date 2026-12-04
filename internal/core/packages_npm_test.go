package core

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestNpmCommandAndInstallPaths(t *testing.T) {
	if got, args := NpmCommand(nil); got != "npm" || len(args) != 0 {
		t.Fatalf("default command: %q %v", got, args)
	}
	configured := []string{"mise", "exec", "--"}
	if got, args := NpmCommand(configured); got != "mise" || !reflect.DeepEqual(args, []string{"exec", "--"}) {
		t.Fatalf("configured command: %q %v", got, args)
	}
	src := NpmSource{Name: "pkg"}
	if got := NpmInstallPath(src, ScopeProject, "/work", "/usr/lib/node_modules"); got != filepath.Join("/work", ".beehive", "npm", "node_modules", "pkg") {
		t.Fatalf("path %q", got)
	}
}
