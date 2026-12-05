package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStateRestoreNoticeListsRestoredNames(t *testing.T) {
	message := StateRestoreNoticeMessage(&RestoreResult{Restored: []string{"data", "helper"}})
	if message.CustomType != IPYTHON_STATE_RESTORED_CUSTOM_TYPE || !message.Display {
		t.Fatalf("unexpected notice metadata: %#v", message)
	}
	var details map[string]any
	if err := json.Unmarshal(message.Details, &details); err != nil || details["restored"] != true {
		t.Fatalf("unexpected notice details: %s (%v)", message.Details, err)
	}
	want := "[python-state-restored]\n\nYour Python kernel state was revived from your previous session. These names are available again: data, helper.\nThe working directory and environment variables were reset to the session defaults; re-apply any os.chdir(...) or os.environ[...] changes you still need."
	if message.Content.Text != want {
		t.Fatalf("notice content mismatch:\n got: %q\nwant: %q", message.Content.Text, want)
	}
}

func TestStateRestoreNoticeForEmptyRestore(t *testing.T) {
	message := StateRestoreNoticeMessage(&RestoreResult{})
	var details map[string]any
	if err := json.Unmarshal(message.Details, &details); err != nil || details["restored"] != false {
		t.Fatalf("unexpected notice details: %s (%v)", message.Details, err)
	}
	if !strings.Contains(message.Content.Text, "the kernel is starting fresh") {
		t.Fatalf("fresh-kernel notice omitted: %s", message.Content.Text)
	}
}

func TestStateRestoreNoticeListsNamesThatNeedRecreating(t *testing.T) {
	message := StateRestoreNoticeMessage(&RestoreResult{
		Restored: []string{"data"},
		Failed:   []SnapshotSkip{{Name: "sock", Reason: "cannot pickle"}},
	})
	if !strings.Contains(message.Content.Text, "These could not be restored and must be recreated if needed: sock.") {
		t.Fatalf("notice omitted the failed variable name: %s", message.Content.Text)
	}
}
