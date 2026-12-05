package daemon

import (
	"errors"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestImageRouteUsesPolicyAndProviderTargetCallbacks(t *testing.T) {
	model := &types.Model{ID: "vision", Provider: "provider", Input: []types.ModelInput{types.ModelInputImage}}
	reference := "provider/vision"
	inputs := ImageModelRoutingInputs{SessionModel: &types.Model{ID: "text", Provider: "provider"}, ImageModelReference: &reference, AvailableModels: []*types.Model{model}, HasConfiguredAuth: func(*types.Model) bool { return true }}
	built := false
	state, err := NewImageRouteState(ImageRouteHooks{
		Inputs: func() (ImageModelRoutingInputs, error) { return inputs, nil },
		BuildRoute: func(resolved *ResolvedImageModel) (*ImageRouteValue, error) {
			built = true
			if resolved.Model != model {
				t.Fatal("provider target builder received wrong model")
			}
			if resolved.ThinkingLevel != types.ThinkingLevelOff {
				t.Fatalf("unset thinking level resolved to %q, want off", resolved.ThinkingLevel)
			}
			return &ImageRouteValue{Target: "target", AgentOverride: "override"}, nil
		},
		Allowlist:     func() (DaemonAllowlist, error) { return DaemonAllowlist{Kind: AllowlistUnrestricted}, nil },
		CurrentTarget: func() any { return "session" }, SetTarget: func(any) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := state.Arm(true); err != nil {
		t.Fatal(err)
	}
	if !built || state.Armed() == nil || state.Armed().Value.ModelID != "vision" {
		t.Fatal("policy route was not built and armed")
	}
}

func TestResolveImageModelOverridePolicy(t *testing.T) {
	textModel := &types.Model{ID: "text", Provider: "provider", Input: []types.ModelInput{types.ModelInputText}}
	vision := &types.Model{ID: "vision", Provider: "provider", Input: []types.ModelInput{types.ModelInputText, types.ModelInputImage}}
	priority := types.ServiceTierPriority
	reference := "VISION"
	inputs := ImageModelRoutingInputs{
		SessionModel: textModel, ThinkingLevel: types.ThinkingLevelHigh,
		ServiceTier: &priority, ImageModelReference: &reference,
		AvailableModels: []*types.Model{vision}, HasConfiguredAuth: func(model *types.Model) bool { return model == vision },
	}
	resolved, err := ResolveImageModelOverride(inputs)
	if err != nil {
		t.Fatal(err)
	}
	if resolved == nil || resolved.Model != vision || resolved.ServiceTier == nil || *resolved.ServiceTier != types.ServiceTierDefault {
		t.Fatalf("resolved route = %#v", resolved)
	}
	if native, err := ResolveImageModelOverride(ImageModelRoutingInputs{SessionModel: vision}); err != nil || native != nil {
		t.Fatalf("native image model decision = %#v, %v", native, err)
	}
	inputs.BlockImages = true
	if blocked, err := ResolveImageModelOverride(inputs); err != nil || blocked != nil {
		t.Fatalf("blocked image decision = %#v, %v", blocked, err)
	}
}

func TestResolveImageModelOverrideRefusesUnauthenticatedOrMissingRoute(t *testing.T) {
	textModel := &types.Model{ID: "text", Provider: "provider", Input: []types.ModelInput{types.ModelInputText}}
	vision := &types.Model{ID: "vision", Provider: "provider", Input: []types.ModelInput{types.ModelInputImage}}
	reference := "provider/vision"
	inputs := ImageModelRoutingInputs{SessionModel: textModel, ImageModelReference: &reference, AvailableModels: []*types.Model{vision}, HasConfiguredAuth: func(*types.Model) bool { return false }}
	if _, err := ResolveImageModelOverride(inputs); err == nil || !strings.Contains(err.Error(), "could not be resolved") {
		t.Fatalf("unauthenticated route error = %v", err)
	}
	inputs.ImageModelReference = nil
	if _, err := ResolveImageModelOverride(inputs); err == nil || !strings.Contains(err.Error(), "Set imageModel in settings.json") {
		t.Fatalf("missing route error = %v", err)
	}
}

func TestCustomMessageCarriesImages(t *testing.T) {
	if CustomMessageCarriesImages(&types.CustomMessage{Content: types.UserContent{Text: "plain"}}) {
		t.Fatal("text custom message reported images")
	}
	if !CustomMessageCarriesImages(&types.CustomMessage{Content: types.UserContent{Blocks: []types.UserContentBlock{{Type: "image"}}}}) {
		t.Fatal("image block was missed")
	}
}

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
