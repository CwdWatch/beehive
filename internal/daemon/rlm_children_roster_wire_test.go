package daemon

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestChildRosterWireDecodesInRuntime(t *testing.T) {
	states := []RunState{
		RunningRunState(),
		ReseededRunState(RunVerdict{Kind: "done"}),
		ReseededRunState(RunVerdict{Kind: "error"}),
		ReseededRunState(RunVerdict{Kind: "cancelled"}),
	}
	rows := make([]any, 0, len(states))
	for _, state := range states {
		record := ChildRecord{ChildID: "child", SessionName: "kid", SessionDir: "/fixture", State: state}
		rows = append(rows, record.Entry(1))
	}
	wire, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	runtimePath, err := filepath.Abs("../../beehive-runtime/src")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", "-c", `import json, sys
from rlm import _subagent_from_payload
rows = json.load(sys.stdin)
assert [ _subagent_from_payload(row).status for row in rows ] == ["running", "completed", "error", "cancelled"]
`)
	cmd.Env = append(os.Environ(), "PYTHONPATH="+runtimePath, "PYTHONDONTWRITEBYTECODE=1")
	cmd.Stdin = strings.NewReader(string(wire))
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("runtime roster decoder: %v\n%s", err, output)
	}
}
