package daemon

import "testing"

func TestWorkflowEffortValidatesRequestedAndInherits(t *testing.T) {
	low := "low"
	selected, err := WorkflowEffort(nil, &low, "subagents.effort")
	if err != nil || selected != &low {
		t.Fatalf("inherited effort = %v, %v; want %q", selected, err, low)
	}
	invalid := "turbo"
	if _, err := WorkflowEffort(&invalid, nil, "effort"); err == nil {
		t.Fatal("invalid requested effort was accepted")
	}
}
