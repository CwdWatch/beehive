package core

import (
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func routingModel(provider, id string, image bool) types.Model {
	inputs := []types.ModelInput{types.ModelInputText}
	if image {
		inputs = append(inputs, types.ModelInputImage)
	}
	return types.Model{ID: id, Name: id, Provider: provider, Api: "anthropic-messages", BaseURL: "https://example.test", Reasoning: true, Input: inputs}
}

func routingInputs(session *types.Model, ref *string, available []types.Model, block bool) ImageModelRoutingInputs {
	priority := types.ServiceTierPriority
	return ImageModelRoutingInputs{
		SessionModel: session, ThinkingLevel: types.ThinkingLevelHigh, ServiceTier: &priority,
		ImageModelReference: ref, AvailableModels: available, HasConfiguredAuth: func(*types.Model) bool { return true }, BlockImages: block,
	}
}

func TestResolveImageModelOverrideRoutesAndClampsSessionFields(t *testing.T) {
	session := routingModel("anthropic", "text-only", false)
	image := routingModel("anthropic", "haiku", true)
	available := []types.Model{session, image}
	ref := "anthropic/haiku"
	resolved, err := ResolveImageModelOverride(routingInputs(&session, &ref, available, false))
	if err != nil {
		t.Fatal(err)
	}
	if resolved == nil || resolved.Model.ID != "haiku" || resolved.ThinkingLevel != types.ThinkingLevelHigh || resolved.ServiceTier == nil || *resolved.ServiceTier != types.ServiceTierDefault {
		t.Fatalf("unexpected routed image model: %+v", resolved)
	}
	resolved.Model.Input[0] = types.ModelInputVideo
	if available[1].Input[0] != types.ModelInputText {
		t.Fatal("resolved model aliases the available model")
	}
}

func TestResolveImageModelOverrideLeavesNativeAndBlockedTurnsAlone(t *testing.T) {
	native := routingModel("anthropic", "vision", true)
	ref := "missing"
	if got, err := ResolveImageModelOverride(routingInputs(&native, &ref, nil, false)); err != nil || got != nil {
		t.Fatalf("native image turn routed: got=%+v err=%v", got, err)
	}
	textOnly := routingModel("anthropic", "text", false)
	if got, err := ResolveImageModelOverride(routingInputs(&textOnly, &ref, nil, true)); err != nil || got != nil {
		t.Fatalf("blocked image turn routed: got=%+v err=%v", got, err)
	}
}

func TestResolveImageModelOverrideReportsActionableRefusals(t *testing.T) {
	session := routingModel("anthropic", "text", false)
	available := []types.Model{session}
	if _, err := ResolveImageModelOverride(routingInputs(&session, nil, available, false)); err == nil || !strings.Contains(err.Error(), "/settings > Models > Primary model") || !strings.Contains(err.Error(), "Set imageModel in settings.json") || !strings.Contains(err.Error(), "Without it the request would silently drop the images") {
		t.Fatalf("required-model error was not actionable: %v", err)
	}
	ref := "openai/gpt-5.4"
	if _, err := ResolveImageModelOverride(routingInputs(&session, &ref, available, false)); err == nil || !strings.Contains(err.Error(), "could not be resolved to an available, image-capable, authenticated model") || !strings.Contains(err.Error(), "authenticate the provider") {
		t.Fatalf("unusable-model error was not actionable: %v", err)
	}
	image := routingModel("anthropic", "haiku", true)
	available = append(available, image)
	ref = "anthropic/haiku"
	inputs := routingInputs(&session, &ref, available, false)
	inputs.HasConfiguredAuth = func(*types.Model) bool { return false }
	if _, err := ResolveImageModelOverride(inputs); err == nil || !strings.Contains(err.Error(), "could not be resolved") {
		t.Fatalf("unauthenticated model accepted: %v", err)
	}
}

func TestResolveImageModelOverrideKeepsPriorityForFastModeModel(t *testing.T) {
	session := routingModel("anthropic", "text", false)
	image := routingModel("openai", "gpt-5.4", true)
	image.Api = "openai-responses"
	available := []types.Model{session, image}
	ref := "openai/gpt-5.4"
	resolved, err := ResolveImageModelOverride(routingInputs(&session, &ref, available, false))
	if err != nil {
		t.Fatal(err)
	}
	if resolved == nil || resolved.ServiceTier == nil || *resolved.ServiceTier != types.ServiceTierPriority {
		t.Fatalf("priority tier was clamped: %+v", resolved)
	}
}
