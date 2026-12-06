package core

import (
	"context"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

type noticeProbeFixture struct{}

func (noticeProbeFixture) HasRunningKernel() bool                           { return true }
func (noticeProbeFixture) PruneOversizedVariables(context.Context) []string { return nil }
func (noticeProbeFixture) ListNamespaceNames(context.Context) []string      { return []string{"fixture"} }

func TestSyncAfterCompactionPublishesDecodableNotice(t *testing.T) {
	loop := agent.NewAgent(agent.AgentOptions{})
	session := InMemory(t.TempDir())
	for i := 0; i < 2; i++ {
		if _, err := SyncAfterCompaction(noticeProbeFixture{}, session, loop); err != nil {
			t.Fatal(err)
		}
	}
	rows := loop.State().Messages
	if len(rows) != 1 {
		t.Fatalf("got %d live messages, want one", len(rows))
	}
	row, ok := LoopMessageToSession(rows[0])
	if !ok || row.Custom.CustomType != IPYTHON_STATE_CUSTOM_TYPE || row.Custom.Display || row.Custom.Content.Text != NoticeContent(nil, []string{"fixture"}) {
		t.Fatalf("live notice failed to decode: %+v", rows[0])
	}
}
