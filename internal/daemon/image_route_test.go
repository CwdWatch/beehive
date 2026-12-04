package daemon

import (
	"errors"
	"testing"
)

func TestImageRouteArmHonorsModelAllowlist(t *testing.T) {
	noted := ""
	state, err := NewImageRouteState(ImageRouteHooks{
		Resolve:       func(bool) (*ImageRouteValue, error) { return &ImageRouteValue{Provider: "p", ModelID: "vision"}, nil },
		Allowlist:     func() (DaemonAllowlist, error) { return SessionModelOverride([]string{"p/text"}, true), nil },
		NoteRefused:   func(surface, selector string) { noted = surface + ":" + selector },
		CurrentTarget: func() any { return nil }, SetTarget: func(any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := state.Arm(true); err == nil {
		t.Fatal("disallowed image model was armed")
	}
	if noted != "image_route:p/vision" {
		t.Fatalf("refusal notice = %q", noted)
	}
	if state.Armed() != nil {
		t.Fatal("refused route was published")
	}
}

func TestImageRouteClearRestoresFreshTargetAndFallback(t *testing.T) {
	session := "initial"
	installed := any(nil)
	override := any(nil)
	failFresh := false
	state, err := NewImageRouteState(ImageRouteHooks{
		Resolve: func(bool) (*ImageRouteValue, error) {
			return &ImageRouteValue{Provider: "p", ModelID: "vision", Target: "routed", AgentOverride: "override"}, nil
		},
		Allowlist:          func() (DaemonAllowlist, error) { return DaemonAllowlist{Kind: AllowlistUnrestricted}, nil },
		CurrentTarget:      func() any { return session },
		SetTarget:          func(target any) { installed = target },
		SetAgentOverride:   func(value any) { override = value },
		ClearAgentOverride: func() { override = nil },
		ResolveSessionTarget: func() (any, error) {
			if failFresh {
				return nil, errors.New("model unavailable")
			}
			return session, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := state.Arm(true); err != nil {
		t.Fatal(err)
	}
	if !state.Apply() {
		t.Fatal("armed route was not applied")
	}
	if installed != "routed" || override != "override" {
		t.Fatalf("route install = target %v, override %v", installed, override)
	}
	session = "changed"
	state.Clear()
	if installed != "changed" || override != nil || state.Armed() != nil {
		t.Fatalf("fresh restore = target %v, override %v, route %v", installed, override, state.Armed())
	}

	if err := state.Arm(true); err != nil {
		t.Fatal(err)
	}
	if !state.Apply() {
		t.Fatal("second route was not applied")
	}
	failFresh = true
	state.Clear()
	if installed != "changed" {
		t.Fatalf("fallback target = %v, want captured changed target", installed)
	}
}
