package ai

import (
	"github.com/csmoke66/beehive/internal/types"
	"testing"
)

func googleLevelMappedModel(id string) Model {
	low, medium, high := "low", "medium", "high"
	return Model{ID: id, Name: id, Api: APIGoogleGenerativeAI, Provider: "google", BaseURL: "https://generativelanguage.googleapis.com/v1beta", Reasoning: true, ThinkingLevelMap: map[types.ModelThinkingLevel]*string{types.ThinkingLevelOff: nil, types.ThinkingLevelMinimal: nil, types.ThinkingLevelLow: &low, types.ThinkingLevelMedium: &medium, types.ThinkingLevelHigh: &high, types.ThinkingLevelXhigh: nil, types.ThinkingLevelMax: nil}, Input: []types.ModelInput{types.ModelInputText, types.ModelInputImage}}
}

func TestGoogleGenerateContentThinkingRouteAndSystemInstruction(t *testing.T) {
	model := googleLevelMappedModel("gemini-4-argon")
	system := "You are terse."
	input := Context{SystemPrompt: &system}
	off := types.ThinkingLevelOff
	offOptions := &SimpleStreamOptions{Reasoning: &off}
	thinking := resolveSimpleGoogleThinking(&model, offOptions)
	params := buildGenerateContentParams(model, input, StreamOptions{}, &thinking, nil)
	config := params["generationConfig"].(map[string]any)["thinkingConfig"].(map[string]any)
	if config["thinkingLevel"] != "LOW" || config["includeThoughts"] != nil {
		t.Fatalf("disabled config = %#v", config)
	}
	if got := params["systemInstruction"].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"]; got != system {
		t.Fatalf("system instruction = %#v", got)
	}
	medium := types.ThinkingLevelMedium
	simple := &SimpleStreamOptions{Reasoning: &medium}
	thinking = resolveSimpleGoogleThinking(&model, simple)
	params = buildGenerateContentParams(model, input, StreamOptions{}, &thinking, nil)
	config = params["generationConfig"].(map[string]any)["thinkingConfig"].(map[string]any)
	if config["thinkingLevel"] != "MEDIUM" || config["includeThoughts"] != true {
		t.Fatalf("Gemini 4 config = %#v", config)
	}
}

func TestGoogle25UsesBudgetRouteEvenWithThinkingLevelMap(t *testing.T) {
	model := googleLevelMappedModel("gemini-2.5-pro")
	medium := types.ThinkingLevelMedium
	thinking := resolveSimpleGoogleThinking(&model, &SimpleStreamOptions{Reasoning: &medium})
	if !thinking.Enabled || thinking.Level != nil || thinking.BudgetTokens == nil {
		t.Fatalf("Gemini 2.5 thinking = %#v", thinking)
	}
	params := buildGenerateContentParams(model, Context{}, StreamOptions{}, &thinking, nil)
	config := params["generationConfig"].(map[string]any)["thinkingConfig"].(map[string]any)
	if _, ok := config["thinkingBudget"]; !ok || config["thinkingLevel"] != nil {
		t.Fatalf("Gemini 2.5 config = %#v", config)
	}
}
