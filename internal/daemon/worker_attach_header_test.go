package daemon

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/core"
	"reflect"
	"strings"
	"testing"
)

func TestLiveSummaryUsesHeaderAndSavedFileUsage(t *testing.T) {
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", t.TempDir())
	path := "s"
	rows := `{"type":"session","id":"s","timestamp":"disk-time","cwd":"/work","parentSession":"disk-parent"}` + "\n" +
		`{"type":"message","id":"m","timestamp":"t","message":{"role":"assistant","timestamp":1,"usage":{"input":10}}}` + "\n"
	seedTranscriptRows(t, strings.Split(strings.TrimSpace(rows), "\n")...)
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	liveParent := "live-parent"
	store.Header.Timestamp = "live-time"
	store.Header.ParentSession = &liveParent
	store.publishStoreState()
	// A later durable usage row must still win over the older in-memory entries.
	transcripts, err := core.DefaultTranscripts()
	if err != nil {
		t.Fatal(err)
	}
	if err := transcripts.Append(context.Background(), "s", `{"type":"message","id":"n","timestamp":"t","message":{"role":"assistant","timestamp":2,"usage":{"input":20}}}`); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadSessionInfo(path)
	if !ok || info.Usage == nil {
		t.Fatal("missing saved usage")
	}
	for _, saved := range []bool{true, false} {
		if !saved {
			store.Path = ""
			store.publishStoreState()
		}
		var inputs summaryInputSnapshot
		capturePublishedSessionSummaryInputs(&inputs, store.publishedSnapshot())
		session := SessionCore{Store: store}
		facts := snapshotSummaryCore(&session)
		facts.actions = sessionSnapshot(&session)
		got := attachSessionSummaryFromFacts(&Worker{}, facts, inputs)
		if got.Created == nil || *got.Created != "live-time" || got.ParentSessionPath == nil || *got.ParentSessionPath != liveParent {
			t.Fatalf("saved=%v: created=%v parent=%v", saved, got.Created, got.ParentSessionPath)
		}
		if saved {
			var gotUsage, wantUsage any
			if err := json.Unmarshal(got.Usage, &gotUsage); err != nil {
				t.Fatal(err)
			}
			wantBytes, err := json.Marshal(info.Usage)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(wantBytes, &wantUsage); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(gotUsage, wantUsage) {
				t.Fatalf("usage=%v want %v", gotUsage, wantUsage)
			}
		}
	}
}
