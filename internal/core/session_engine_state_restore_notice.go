package core

import (
	"encoding/json"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

const IPYTHON_STATE_RESTORED_CUSTOM_TYPE = "ipython_state_restored"

// NoticeContent formats the resumed-kernel state notice shown before the first turn.
func StateRestoreNoticeContent(result *RestoreResult) string {
	lines := []string{"[python-state-restored]", ""}
	if len(result.Restored) == 0 {
		lines = append(lines, "Your previous Python kernel state could not be revived; the kernel is starting fresh, so re-create any variables, imports, or loaded data you need.")
	} else {
		lines = append(lines, "Your Python kernel state was revived from your previous session. These names are available again: "+strings.Join(result.Restored, ", ")+".")
	}
	if len(result.Failed) != 0 {
		names := make([]string, len(result.Failed))
		for i, skip := range result.Failed {
			names[i] = skip.Name
		}
		lines = append(lines, "These could not be restored and must be recreated if needed: "+strings.Join(names, ", ")+".")
	}
	lines = append(lines, "The working directory and environment variables were reset to the session defaults; re-apply any os.chdir(...) or os.environ[...] changes you still need.")
	return strings.Join(lines, "\n")
}

// NoticeMessage builds the visible custom row for the next admitted turn.
func StateRestoreNoticeMessage(result *RestoreResult) CustomMessage {
	details, _ := json.Marshal(map[string]bool{"restored": len(result.Restored) != 0})
	return CustomMessage{CustomType: IPYTHON_STATE_RESTORED_CUSTOM_TYPE, Content: types.UserContent{Text: StateRestoreNoticeContent(result)}, Display: true, Details: details, Timestamp: NowMillis(), Rest: types.NewOrderedObject()}
}
