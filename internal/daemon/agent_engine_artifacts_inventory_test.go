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

func TestArtifactReferenceNormalizesProjectedSeparators(t *testing.T) {
	got := ArtifactReference("s", "/work/project", "skill", `/work/project/notes\draft.md`)
	want := map[string]string{
		"id": "artifact_853298284b326f69", "sessionId": "s", "type": "skill",
		"logicalPath": "notes/draft.md", "relativePath": "notes/draft.md",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}
