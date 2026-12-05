package daemon

import (
	"os"
	"reflect"
	"testing"
)

func TestArtifactReferenceDoesNotResolveRelativePathsAgainstProcessDirectory(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	got := ArtifactReference("s", cwd, "skill", "skills/example.md")
	want := map[string]string{"id": got["id"], "sessionId": "s", "type": "skill", "logicalPath": "example.md"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}
