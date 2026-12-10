package daemon

import (
	"context"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestSessionMessagesQueryUsesTranscriptDatabase(t *testing.T) {
	transcripts, err := core.TranscriptsForHome(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := transcripts.Create(ctx, "saved", `{"type":"session","version":3,"id":"saved","timestamp":"t","cwd":"/work"}`); err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Append(ctx, "saved", `{"type":"message","id":"one","timestamp":"t","message":{"role":"user","timestamp":1,"content":"one"}}`, `{"type":"message","id":"two","parentId":"one","timestamp":"t","message":{"role":"user","timestamp":2,"content":"two"}}`); err != nil {
		t.Fatal(err)
	}
	query, err := NewSessionMessagesQuery(-1, 1, []string{"user"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := query.ReadTranscript(transcripts, "/legacy/123_saved.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 2 || len(result.Rows) != 1 || result.Rows[0].ID != "two" {
		t.Fatalf("messages = %#v", result)
	}
}
