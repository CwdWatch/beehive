package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestInboxNoticeNumericMetadataSurvivesPersistenceAndRead(t *testing.T) {
	details := json.RawMessage(`{"command":"fixture","exitCode":0,"value":9007199254740993}`)
	notices := []InboxNotice{}
	bash, ok := InboxNoticeFields(KernelNotice{Row: CustomMessage{CustomType: ASYNC_BASH_COMPLETION_CUSTOM_TYPE, Content: types.UserContent{Text: "done"}, Details: details}})
	if !ok {
		t.Fatal("bash notice rejected")
	}
	notices = append(notices, bash)
	heartbeat, ok := HeartbeatNoticeFields("job", CustomMessage{Content: types.UserContent{Text: "fired"}, Details: details})
	if !ok {
		t.Fatal("heartbeat notice rejected")
	}
	notices = append(notices, heartbeat)
	dir := t.TempDir()
	inbox := OpenSessionInbox(dir)
	for _, notice := range notices {
		inbox.Push(notice, 9007199254740993)
	}
	inbox = OpenSessionInbox(dir)
	var handlers HostRequestHandlers
	RegisterInboxHostHandlers(inbox, &handlers)
	read, _ := handlers.Get(InboxReadRequestType)
	result, err := read(HostRequestPayload{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(result), `"value":9007199254740993`) != 2 || strings.Count(string(result), `"arrivedAtMs":9007199254740993`) != 2 || !strings.Contains(string(result), `"exitClass":"success"`) {
		t.Fatalf("read: %s", result)
	}
}
