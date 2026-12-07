package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestInboxReopenPreservesNestedMetadataOrder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, InboxJournalFile)
	line := `{"kind":"message","id":"inbox-1","class":"agent-message","arrivedAtMs":1,"text":"hi","meta":{"z":{"b":1,"a":2},"a":[{"y":3,"x":4}],"priority":"high"}}`
	if err := os.WriteFile(path, []byte(line+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	inbox := OpenSessionInbox(dir)
	if inbox.PersistenceError() != nil {
		t.Fatal(*inbox.PersistenceError())
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"kind":"counter","nextId":1}` + "\n" + line + "\n"
	if string(got) != want {
		t.Fatalf("journal mismatch\ngot: %s\nwant: %s", got, want)
	}
	messages := inbox.WaitingMessages()
	meta, ok := messages[0].Meta.(map[string]any)
	if !ok || meta["priority"] != "high" || messages[0].Priority() != InboxPriorityHigh {
		t.Fatalf("runtime metadata: %#v", messages[0].Meta)
	}
	meta["priority"] = "low"
	encoded, err := json.Marshal(messages[0])
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["meta"].(map[string]any)["priority"] != "low" {
		t.Fatalf("mutation lost: %s", encoded)
	}
	inbox.compact()
	got, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(got), []byte("\n"))
	if err := json.Unmarshal(lines[1], &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["meta"].(map[string]any)["priority"] != "low" {
		t.Fatalf("compaction lost mutation: %s", got)
	}
}

func TestInboxDrainPreservesReplayedMetadataOrderAndNumbers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, InboxJournalFile)
	lines := `{"kind":"message","id":"inbox-1","class":"agent-message","arrivedAtMs":1,"text":"hi","meta":{"z":[9007199254740993,{"b":2,"a":1}],"a":null}}` + "\n" + `{"kind":"message","id":"inbox-2","class":"heartbeat","arrivedAtMs":2,"text":"tick","meta":null}` + "\n"
	if err := os.WriteFile(path, []byte(lines), 0600); err != nil {
		t.Fatal(err)
	}
	inbox := OpenSessionInbox(dir)
	var handlers HostRequestHandlers
	RegisterInboxHostHandlers(inbox, &handlers)
	read, _ := handlers.Get(InboxReadRequestType)
	result, err := read(HostRequestPayload{})
	if err != nil {
		t.Fatal(err)
	}
	want := `"meta":{"z":[9007199254740993,{"b":2,"a":1}],"a":null}`
	if !bytes.Contains(result, []byte(want)) || !bytes.Contains(result, []byte(`"meta":null`)) {
		t.Fatalf("drain: %s", result)
	}
}
