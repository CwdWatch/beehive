package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

func TestChildWireFields(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	results := make(chan ParsedDaemonCommand, 2)
	errors := make(chan error, 2)
	go func() {
		for range 2 {
			conn, err := listener.Accept()
			if err != nil {
				errors <- err
				return
			}
			fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
			line, err := bufio.NewReader(conn).ReadString('\n')
			if err != nil {
				errors <- err
				conn.Close()
				return
			}
			parsed, err := ParseDaemonCommandLine(line)
			if err != nil {
				errors <- err
				reply, _ := json.Marshal(map[string]any{"id": "link-1", "success": false, "error": err.Error()})
				fmt.Fprintln(conn, string(reply))
			} else {
				results <- parsed
				fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
			}
			conn.Close()
		}
	}()
	host := NewSupervisorChildSessions(NewSupervisorLink(listener.Addr().String()), t.TempDir(), "parent", "token")
	row := `{"role":"custom","customType":"agent_message","content":"task","display":true,"timestamp":1}`
	if err := host.promptChild(context.Background(), "child", "task", &row); err != nil {
		t.Fatal(err)
	}
	host.deliverTerminalNotice(&ChildRecord{ChildID: "child", SessionName: "kid"}, core.CreateRlmChildFailureMessage("child", "kid", "failed", 1))
	for _, want := range []string{"prompt", "follow_up"} {
		select {
		case err := <-errors:
			t.Fatal(err)
		case got := <-results:
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(got.Command, &fields); err != nil {
				t.Fatal(err)
			}
			if got.Type != want || len(fields["customMessage"]) == 0 || (want == "follow_up" && len(fields["rlmNoticeNonce"]) == 0) {
				t.Fatalf("unexpected %s command: %s", want, got.Command)
			}
		}
	}
}

func TestChildAnswerFallbackUsesOnlyTextBlocks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "child.jsonl")
	journal := `{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"first"},{"type":"text","text":null},42,{"type":"text","text":19},{"Type":"text","text":"wrong key"},{"type":"thinking","text":"secret"},{"type":"text","text":"second"}]}}` + "\n"
	seedChildTranscript(t, filepath.Dir(path), "child", journal)
	if got := testChildAnswer(filepath.Dir(path), path); got != "first second" {
		t.Fatalf("fallback answer = %q, want %q", got, "first second")
	}
}

func TestChildAnswerFallbackIgnoresCaseVariantJSONKeys(t *testing.T) {
	for _, row := range []string{
		`{"Type":"message","message":{"role":"assistant","content":"malformed"}}`,
		`{"type":"message","Message":{"role":"assistant","content":"malformed"}}`,
		`{"type":"message","message":{"Role":"assistant","content":"malformed"}}`,
		`{"type":"message","message":{"role":"assistant","Content":"malformed"}}`,
	} {
		path := filepath.Join(t.TempDir(), "child.jsonl")
		const valid = `{"type":"message","message":{"role":"assistant","content":"valid"}}` + "\n"
		seedChildTranscript(t, filepath.Dir(path), "child", valid+row)
		if got := testChildAnswer(filepath.Dir(path), path); got != "valid" {
			t.Errorf("fallback answer = %q after %s, want valid", got, row)
		}
	}
}

func TestChildAnswerFallbackContinuesPastLongJournalRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "child.jsonl")
	const before = `{"type":"message","message":{"role":"assistant","content":"old"}}` + "\n"
	const after = `{"type":"message","message":{"role":"assistant","content":"new"}}`
	journal := before + `{"type":"custom","data":"` + strings.Repeat("x", 16<<20) + `"}` + "\n" + after
	seedChildTranscript(t, filepath.Dir(path), "child", journal)
	if got := testChildAnswer(filepath.Dir(path), path); got != "new" {
		t.Fatalf("fallback answer = %q, want newest answer", got)
	}
}

func TestFailedChildCapsSavedAnswerLikeRust(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "child.jsonl")
	prefix := strings.Repeat("界", AnswerTextMaxChars-4)
	answer := prefix + "\u2003more text"
	row := map[string]any{"type": "message", "message": map[string]any{
		"role": "assistant", "content": []map[string]any{{"type": "text", "text": answer}},
	}}
	data, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	seedChildTranscript(t, filepath.Dir(path), "child", string(data))
	children := NewSupervisorChildSessions(nil, dir, "parent", "")
	children.Register(ChildRecord{ChildID: "child", SessionFile: &path, rlmChildRecordExtra: rlmChildRecordExtra{factory: true}})
	if !children.settleFailed("child", "fixture failure") {
		t.Fatal("child did not settle")
	}
	got := children.Find("child").answerText
	if got == nil || *got != prefix+"..." {
		t.Fatal("saved answer did not preserve the Unicode prefix, trim the boundary space and append an ellipsis")
	}
}

func TestConfiguredChildThinkingOverridesRequestAndParent(t *testing.T) {
	log := filepath.Join(t.TempDir(), "sessions", "root.jsonl")
	configured := core.ThinkingLevelSetting("medium")
	if _, err := core.SetSubagentEffort(log, &configured); err != nil {
		t.Fatal(err)
	}
	sessionFile := log
	policy, err := (&SupervisorChildSessions{}).childPolicy(ParentIdentity{
		SessionFile: &sessionFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	requested, inherited := "high", "low"
	got, err := resolveThinking(policy.ConfiguredThinking, &requested, &inherited)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || *got != string(configured) {
		t.Fatalf("resolved thinking = %v, want %q", got, configured)
	}
}

func TestListSubagentsShowsStreamingFollowUp(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	steps := []struct{ flags, status string }{
		{`"isStreaming":true`, "running"},
		{`"isStreaming":false,"hasBackgroundBash":true`, "running"},
		{`"isStreaming":false,"hasBackgroundBash":false`, "completed"},
	}
	go func() {
		for _, step := range steps {
			for range 3 { // goal probe, Python roster, then worker RPC
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
				_, _ = bufio.NewReader(conn).ReadString('\n')
				fmt.Fprintf(conn, `{"id":"link-1","success":true,"data":{"peers":[{"rlmChildId":"child","activeSessionId":"revived",%s}]}}`+"\n", step.flags)
				conn.Close()
			}
		}
	}()
	host := NewSupervisorChildSessions(NewSupervisorLink(listener.Addr().String()), "", "parent", "token")
	host.Register(ChildRecord{ChildID: "child", ActiveSessionID: "active", State: ReseededRunState(RunVerdict{Kind: "done"}), rlmChildRecordExtra: rlmChildRecordExtra{promptAdmitted: true, repliedSinceTask: true}})
	engine := &AgentSessionEngine{children: host}
	getters := (&Worker{Engine: engine}).workerStateGetters()
	for _, step := range steps {
		if held := engine.refreshGoalContinuationWork().WorkUnsettled; held != (step.status == "running") {
			t.Errorf("goal held for %s = %v", step.flags, held)
		}
		rows, err := host.ListSubagents()
		if err != nil || len(rows) != 1 || rows[0].Status != step.status {
			t.Fatalf("follow-up roster for %s = %#v, error %v; want %s", step.flags, rows, err, step.status)
		}
		wire, err := getters.RLMChildren(context.Background())
		var child struct {
			Status string `json:"status"`
			Active string `json:"active_session_id"`
		}
		if err != nil || len(wire) != 1 || json.Unmarshal(wire[0], &child) != nil || child.Status != step.status || child.Active != "revived" {
			t.Fatalf("worker RPC for %s: %s, %v", step.flags, wire, err)
		}
	}
}

func TestSettleNoticeIncludesFullAnswer(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	commands := make(chan ParsedDaemonCommand, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
		line, _ := bufio.NewReader(conn).ReadString('\n')
		command, err := ParseDaemonCommandLine(line)
		if err == nil {
			commands <- command
		}
		fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
	}()
	answer := strings.Repeat("full answer ", 6000)
	path := filepath.Join(t.TempDir(), "child.jsonl")
	data, err := json.Marshal(map[string]any{"type": "message", "message": map[string]any{"role": "assistant", "content": answer}})
	if err != nil {
		t.Fatal(err)
	}
	seedChildTranscript(t, filepath.Dir(path), "child", string(data))
	preview := CompactRLMText(answer)
	host := NewSupervisorChildSessions(NewSupervisorLink(listener.Addr().String()), filepath.Dir(path), "parent", "token")
	host.Register(ChildRecord{ChildID: "child", SessionFile: &path, AnswerPreview: &preview, State: ReseededRunState(RunVerdict{Kind: "done"})})
	if !host.deliverSettleNotice(host.Find("child")) {
		t.Fatal("notice failed")
	}
	command := <-commands
	var payload map[string]any
	if err := json.Unmarshal(command.Command, &payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload["message"].(string), answer) {
		t.Fatal("notice omitted full answer")
	}
}

func TestFailedChildNoticeRetriesAfterDeliveryFailure(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for _, success := range []bool{false, true} {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
			_, _ = bufio.NewReader(conn).ReadString('\n')
			if success {
				fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
			} else {
				fmt.Fprintln(conn, `{"id":"link-1","success":false,"error":"unavailable"}`)
			}
			conn.Close()
		}
	}()
	host := NewSupervisorChildSessions(NewSupervisorLink(listener.Addr().String()), "", "parent", "token")
	preview := "answer"
	host.Register(ChildRecord{ChildID: "child", AnswerPreview: &preview, State: RunningRunState(), rlmChildRecordExtra: rlmChildRecordExtra{answerCaptured: true}})
	if host.settleFailed("child", "fixture failure") {
		t.Fatal("failed delivery reported settled")
	}
	record := host.Find("child")
	if record.noticeDelivered {
		t.Fatal("failed notice marked delivered")
	}
	if !host.deliverSettleNotice(record) || !record.noticeDelivered {
		t.Fatal("failed notice did not retry")
	}
}

func TestSettleNoticeRetriesFailedDelivery(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for _, success := range []bool{false, true} {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
			_, _ = bufio.NewReader(conn).ReadString('\n')
			if success {
				fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
			} else {
				fmt.Fprintln(conn, `{"id":"link-1","success":false,"error":"unavailable"}`)
			}
			conn.Close()
		}
	}()
	host := NewSupervisorChildSessions(NewSupervisorLink(listener.Addr().String()), "", "parent", "token")
	host.Register(ChildRecord{ChildID: "child", State: ReseededRunState(RunVerdict{Kind: "done"})})
	record := host.Find("child")
	host.deliverSettleNotice(record)
	if record.noticeDelivered {
		t.Fatal("failed notice marked delivered")
	}
	host.deliverSettleNotice(record)
	if !record.noticeDelivered {
		t.Fatal("successful notice not marked delivered")
	}
}

func TestChildTurnNoticePreservesLongAnswer(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	commands := make(chan ParsedDaemonCommand, 16)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
			line, _ := bufio.NewReader(conn).ReadString('\n')
			command, err := ParseDaemonCommandLine(line)
			if err == nil {
				commands <- command
			}
			fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
			conn.Close()
		}
	}()
	answer := strings.Repeat("界", core.DefaultAgentMessageMaxChars*2) + "END_OF_ANSWER"
	if err := sendChildTurnNotice(context.Background(), NewSupervisorLink(listener.Addr().String()), "child", "parent", "notice-id", answer); err != nil {
		t.Fatal(err)
	}
	var combined string
	for len(commands) > 0 {
		cmd := <-commands
		var payload map[string]any
		if err := json.Unmarshal(cmd.Command, &payload); err != nil {
			t.Fatal(err)
		}
		text := payload["message"].(string)
		if _, err := core.NormalizeAgentSessionMessage(text); err != nil {
			t.Fatalf("invalid notice: %v", err)
		}
		combined += text
	}
	if strings.Count(combined, "界") != core.DefaultAgentMessageMaxChars*2 || !strings.Contains(combined, "END_OF_ANSWER") {
		t.Fatal("notice did not preserve the complete answer")
	}
}

func TestChildTurnNoticeReachesSupervisor(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	commands := make(chan ParsedDaemonCommand, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
		line, _ := bufio.NewReader(conn).ReadString('\n')
		command, err := ParseDaemonCommandLine(line)
		if err == nil {
			commands <- command
		}
		fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
	}()
	err = sendChildTurnNotice(context.Background(), NewSupervisorLink(listener.Addr().String()), "child", "parent", "notice-id", "final answer")
	if err != nil {
		t.Fatal(err)
	}
	cmd := <-commands
	var payload map[string]any
	if err := json.Unmarshal(cmd.Command, &payload); err != nil {
		t.Fatal(err)
	}
	if cmd.Type != "send_message" || payload["targetActiveSessionId"] != "parent" || !strings.Contains(payload["message"].(string), "final answer") {
		t.Fatalf("notice command: %#v", payload)
	}
}

func TestChildTurnNoticePersistsMarker(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
		_, _ = bufio.NewReader(conn).ReadString('\n')
		fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
	}()
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	engine := &AgentSessionEngine{link: NewSupervisorLink(listener.Addr().String())}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "child-active"}, engine)
	child, parent := "child", "parent"
	worker.Core.RLMChildID, worker.Core.ParentSessionID = &child, &parent
	worker.Core.Store = NewSessionFile(dir, nil, 0)
	worker.Core.Store.Path = worker.Core.Store.Header.ID
	worker.Core.Store.AppendMessage(json.RawMessage(`{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"answer"}]}`), "")
	if err := worker.Core.Store.Rewrite(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	loopCtx, stopLoop := context.WithCancel(context.Background())
	loop := newSessionLoop(loopCtx, worker.Core)
	worker.sessionMu.Lock()
	worker.sessionLoop, worker.sessionRefs = loop, 1
	worker.sessionMu.Unlock()
	defer func() { stopLoop(); <-loop.stopped }()
	done := make(chan struct{})
	go func() { worker.queueChildTurnNotice(ctx, false); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("notice capture did not complete")
	}
	if err := loop.WaitFor(ctx, func(snapshot *SessionSnapshot) bool {
		store := snapshot.storeSnapshot()
		if store == nil {
			return false
		}
		for _, row := range store.entries {
			if row.Type == "custom" && string(row.Fields["customType"]) == `"rlm_turn_end_notice"` {
				return true
			}
		}
		return false
	}); err != nil {
		t.Fatal("notice marker was not persisted")
	}
}

func TestChildFollowUpWithoutReplySendsAnswer(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	commands := make(chan ParsedDaemonCommand, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
		line, _ := bufio.NewReader(conn).ReadString('\n')
		command, err := ParseDaemonCommandLine(line)
		if err == nil {
			commands <- command
		}
		fmt.Fprintln(conn, `{"id":"link-1","success":true}`)
	}()
	path := filepath.Join(t.TempDir(), "child.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"follow-up answer"}]}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	engine := &AgentSessionEngine{link: NewSupervisorLink(listener.Addr().String())}
	worker := NewWorker(WorkerConfig{ActiveSessionID: "child-active"}, engine)
	child, parent := "sub-child", "parent-durable"
	worker.Core.RLMChildID, worker.Core.ParentSessionID = &child, &parent
	worker.Core.Store = &SessionFile{Path: path}
	worker.Core.Store.AppendMessage(json.RawMessage(`{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"follow-up answer"}]}`), "")
	engine.beginChildTurn()
	worker.reportChildTurnEnd(context.Background(), []QueuedItem{{Message: "follow-up"}}, TurnSettle{Kind: TurnCompleted}, false)
	select {
	case command := <-commands:
		var payload map[string]any
		if err := json.Unmarshal(command.Command, &payload); err != nil {
			t.Fatal(err)
		}
		if command.Type != "send_message" || payload["targetActiveSessionId"] != parent || !strings.Contains(payload["message"].(string), "follow-up answer") {
			t.Fatalf("notice: %#v", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("child follow-up did not send a notice")
	}
	// The sender writes its turn-end marker after the supervisor acknowledges the notice.
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		var pending bool
		worker.mutateCoreForTest(t, func(c *SessionCore) { _, _, pending = pendingChildTurnNotice(c.Store.Branch(), false) })
		if !pending {
			break
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("child turn-end marker was not persisted")
		}
	}
}

func TestRecoverChildTurnNoticeOnlyOnce(t *testing.T) {
	rows := []SessionStoreEntry{
		{Type: "message", ID: "user", Fields: map[string]json.RawMessage{"message": json.RawMessage(`{"role":"user","content":"follow up"}`)}},
		{Type: "message", ID: "answer", Fields: map[string]json.RawMessage{"message": json.RawMessage(`{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"the answer"}]}`)}},
	}
	id, answer, ok := pendingChildTurnNotice(rows, true)
	if !ok || id != "answer" || answer != "the answer" {
		t.Fatalf("pending notice = %q %q %v", id, answer, ok)
	}
	rows = append(rows, SessionStoreEntry{Type: "custom", Fields: map[string]json.RawMessage{"customType": json.RawMessage(`"rlm_turn_end_notice"`), "data": json.RawMessage(`{"turnId":"answer"}`)}})
	if _, _, ok := pendingChildTurnNotice(rows, true); ok {
		t.Fatal("already sent notice was recovered again")
	}
}

// Recovery cannot tell whether a text-free turn was waiting on background work, so after a
// restart it does not re-send one.
func TestRecoveredTextFreeChildTurnSendsNoNotice(t *testing.T) {
	rows := []SessionStoreEntry{
		{Type: "message", ID: "user", Fields: map[string]json.RawMessage{"message": json.RawMessage(`{"role":"user","content":"follow up"}`)}},
		{Type: "message", ID: "answer", Fields: map[string]json.RawMessage{"message": json.RawMessage(`{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"  "}]}`)}},
	}
	if _, _, ok := pendingChildTurnNotice(rows, true); ok {
		t.Fatal("text-free turn produced a notice")
	}
}

func TestChildTranscriptFallbackDatabase(t *testing.T) {
	home := t.TempDir()
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.Create(ctx, "child", `{"type":"session","id":"child"}`); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(ctx, "child", `{"type":"message","message":{"role":"assistant","content":"answer","stopReason":"error","errorMessage":"failed"}}`); err != nil {
		t.Fatal(err)
	}
	if got := lastAssistantTextFromFile(home, "/absent/child.jsonl"); got == nil || *got != "answer" {
		t.Fatalf("answer=%v", got)
	}
	if got := finalTurnErrorFromFile(home, "/absent/child.jsonl"); got == nil || *got != "Error: failed" {
		t.Fatalf("error=%v", got)
	}
}

func seedChildTranscript(t *testing.T, home, id, lines string) {
	t.Helper()
	store, err := core.TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(context.Background(), id, `{"type":"session","id":"`+id+`"}`); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(context.Background(), id, strings.Split(strings.TrimSpace(lines), "\n")...); err != nil {
		t.Fatal(err)
	}
}

func testChildAnswer(home, ref string) string {
	answer := lastAssistantTextFromFile(home, ref)
	if answer == nil {
		return ""
	}
	return *answer
}

func TestWorkflowParentContextDatabase(t *testing.T) {
	home := t.TempDir()
	seedChildTranscript(t, home, "child", `{"type":"message","id":"m1","message":{"role":"user","content":"hello","timestamp":1}}`)
	got, err := workflowParentContext(home, "/missing/child.jsonl", 1000)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "hello") {
		t.Fatalf("context=%s", data)
	}
}
