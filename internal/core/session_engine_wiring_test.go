package core

import (
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestApplyImageModelRoutingTreatsTypedNilAsNoRoute(t *testing.T) {
	loop := agent.NewAgent(agent.AgentOptions{})
	loop.SetModelOverride(&agent.AgentModelOverride{Model: agent.Model{ID: "stale"}})
	var swapped any = &ResolvedImageModel{}
	decisions := 0
	session := &AgentSession{
		Agent: loop,
		ImageModelRouter: &ImageModelRouter{
			Decide: func(bool, string) (any, error) {
				decisions++
				return (*ResolvedImageModel)(nil), nil
			},
			SwapTarget: func(target any) { swapped = target },
		},
	}

	if err := session.ApplyImageModelRouting(nil, nil); err != nil {
		t.Fatalf("ApplyImageModelRouting() error = %v", err)
	}
	if decisions != 1 {
		t.Fatalf("router decisions = %d, want 1", decisions)
	}
	if swapped != nil {
		t.Fatalf("routed target = %#v, want nil", swapped)
	}
	if got := loop.ModelOverride(); got != nil {
		t.Fatalf("model override = %+v, want nil", got)
	}
}
