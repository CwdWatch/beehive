package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLiveSummaryUsesHeaderAndSavedFileUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := `{"type":"session","id":"s","timestamp":"disk-time","cwd":"/work","parentSession":"disk-parent"}` + "\n" +
		`{"type":"message","id":"m","timestamp":"t","message":{"role":"assistant","timestamp":1,"usage":{"input":10}}}` + "\n"
	if err := os.WriteFile(path, []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	liveParent := "live-parent"
	store.Header.Timestamp = "live-time"
	store.Header.ParentSession = &liveParent
	store.publishStoreState()
	// A later durable usage row must still win over the older in-memory entries.
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteString(`{"type":"message","id":"n","timestamp":"t","message":{"role":"assistant","timestamp":2,"usage":{"input":20}}}` + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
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
		captureSessionSummaryInputs(&inputs, store)
		got := attachSessionSummaryWithInputs(&Worker{}, SessionCore{Store: store}, inputs)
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
