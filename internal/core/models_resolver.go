package core

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

func DefaultModelPerProvider(provider string) *string {
	var model string
	switch provider {
	case "amazon-bedrock":
		model = "us.anthropic.claude-opus-4-6-v1"
	case "anthropic":
		model = "claude-opus-4-7"
	case "openai", "azure-openai-responses", "github-copilot":
		model = "gpt-5.4"
	case "openai-codex":
		model = "gpt-5.5"
	case "deepseek":
		model = "deepseek-v4-pro"
	case "google", "google-vertex":
		model = "gemini-3.1-pro-preview"
	case "openrouter":
		model = "moonshotai/kimi-k2.6"
	case "orcarouter":
		model = "anthropic/claude-sonnet-4.6"
	case "vercel-ai-gateway":
		model = "zai/glm-5.1"
	case "xai":
		model = "grok-4.20-0309-reasoning"
	case "groq":
		model = "openai/gpt-oss-120b"
	case "cerebras":
		model = "gpt-oss-120b"
	case "zai":
		model = "glm-5.3"
	case "mistral":
		model = "devstral-medium-latest"
	case "minimax", "minimax-cn":
		model = "MiniMax-M2.7"
	case "moonshotai", "moonshotai-cn", "opencode", "opencode-go":
		model = "kimi-k2.6"
	case "huggingface":
		model = "moonshotai/Kimi-K2.6"
	case "fireworks":
		model = "accounts/fireworks/models/kimi-k2p6"
	case "kimi-coding":
		model = "kimi-for-coding"
	case "cloudflare-workers-ai":
		model = "@cf/moonshotai/kimi-k2.6"
	case "cloudflare-ai-gateway":
		model = "claude-sonnet-4.5"
	case "xiaomi", "xiaomi-token-plan-cn", "xiaomi-token-plan-ams", "xiaomi-token-plan-sgp":
		model = "mimo-v2.5-pro"
	default:
		return nil
	}
	return &model
}

type ScopedModel struct {
	Model         types.Model
	ThinkingLevel *types.ModelThinkingLevel
}

type ResolveCLIModelResult struct {
	Model         *types.Model
	ThinkingLevel *types.ModelThinkingLevel
	Warning       *string
	Error         *string
}

type InitialModelOptions struct {
	CLIProvider     *string
	CLIModel        *string
	ScopedModels    []ScopedModel
	IsContinuing    bool
	DefaultProvider *string
	DefaultModelID  *string
	AllModels       []types.Model
	AvailableModels []types.Model
}

type parsedModelPattern struct {
	model         *types.Model
	thinkingLevel *types.ModelThinkingLevel
	warning       *string
}

func parseModelPattern(pattern string, available []types.Model, strict bool) parsedModelPattern {
	if exact := FindExactModelReferenceMatch(pattern, available); exact != nil {
		return parsedModelPattern{model: exact}
	}
	if exact := FuzzyMatchModel(pattern, available); exact != nil {
		return parsedModelPattern{model: exact}
	}
	lastColon := strings.LastIndexByte(pattern, ':')
	if lastColon < 0 {
		return parsedModelPattern{}
	}
	prefix, suffix := pattern[:lastColon], pattern[lastColon+1:]
	level := types.ThinkingLevelFromStr(suffix)
	if level != nil {
		result := parseModelPattern(prefix, available, strict)
		if result.model != nil {
			result.thinkingLevel = level
		}
		return result
	}
	if strict {
		return parsedModelPattern{}
	}
	result := parseModelPattern(prefix, available, strict)
	if result.model != nil {
		warning := fmt.Sprintf("Invalid thinking level %q in pattern %q. Using default instead.", suffix, pattern)
		result.warning = &warning
	}
	return result
}

func patternMatches(pattern string, available []types.Model) ([]*types.Model, *types.ModelThinkingLevel, *string) {
	if strings.ContainsAny(pattern, "*?[") {
		globPattern := pattern
		var thinkingLevel *types.ModelThinkingLevel
		if colon := strings.LastIndexByte(pattern, ':'); colon >= 0 {
			if level := types.ThinkingLevelFromStr(pattern[colon+1:]); level != nil {
				globPattern = pattern[:colon]
				thinkingLevel = level
			}
		}
		var matching []*types.Model
		for i := range available {
			if resolverGlobMatches(globPattern, &available[i]) {
				matching = append(matching, &available[i])
			}
		}
		return matching, thinkingLevel, nil
	}
	parsed := parseModelPattern(pattern, available, false)
	if parsed.model == nil {
		return nil, parsed.thinkingLevel, parsed.warning
	}
	return []*types.Model{parsed.model}, parsed.thinkingLevel, parsed.warning
}

func resolverGlobMatches(pattern string, model *types.Model) bool {
	pattern = strings.ToLower(pattern)
	fullID := strings.ToLower(model.Provider + "/" + model.ID)
	id := strings.ToLower(model.ID)
	return globMatch(pattern, fullID) || globMatch(pattern, id)
}

func globMatch(pattern, value string) bool {
	p, v := []rune(pattern), []rune(value)
	memo := make(map[[2]int]bool)
	seen := make(map[[2]int]bool)
	var match func(int, int) bool
	match = func(i, j int) bool {
		key := [2]int{i, j}
		if seen[key] {
			return memo[key]
		}
		seen[key] = true
		result := false
		if i == len(p) {
			result = j == len(v)
		} else {
			switch p[i] {
			case '*':
				result = match(i+1, j) || j < len(v) && match(i, j+1)
			case '?':
				result = j < len(v) && match(i+1, j+1)
			case '[':
				end := i + 1
				for end < len(p) && p[end] != ']' {
					end++
				}
				if end < len(p) && j < len(v) && globClassMatches(p[i+1:end], v[j]) {
					result = match(end+1, j+1)
				}
			case '\\':
				if i+1 < len(p) {
					result = j < len(v) && p[i+1] == v[j] && match(i+2, j+1)
				} else {
					result = j < len(v) && p[i] == v[j] && match(i+1, j+1)
				}
			default:
				result = j < len(v) && p[i] == v[j] && match(i+1, j+1)
			}
		}
		memo[key] = result
		return result
	}
	return match(0, 0)
}

func globClassMatches(class []rune, value rune) bool {
	negate := false
	if len(class) > 0 && (class[0] == '!' || class[0] == '^') {
		negate = true
		class = class[1:]
	}
	matched := false
	for i := 0; i < len(class); i++ {
		if i+2 < len(class) && class[i+1] == '-' {
			if value >= class[i] && value <= class[i+2] {
				matched = true
			}
			i += 2
		} else if value == class[i] {
			matched = true
		}
	}
	if negate {
		return !matched
	}
	return matched
}

func ResolveModelScopeFromModels(patterns []string, available []types.Model) []ScopedModel {
	var scoped []ScopedModel
	for _, pattern := range patterns {
		matching, thinkingLevel, warning := patternMatches(pattern, available)
		if warning != nil {
			fmt.Fprintf(os.Stderr, "Warning: %s\n", *warning)
		}
		if len(matching) == 0 {
			fmt.Fprintf(os.Stderr, "Warning: No models match pattern %q\n", pattern)
			continue
		}
		for _, model := range matching {
			duplicate := false
			for _, existing := range scoped {
				if existing.Model.Provider == model.Provider && existing.Model.ID == model.ID {
					duplicate = true
					break
				}
			}
			if duplicate {
				continue
			}
			var levelCopy *types.ModelThinkingLevel
			if thinkingLevel != nil {
				value := *thinkingLevel
				levelCopy = &value
			}
			scoped = append(scoped, ScopedModel{Model: cloneModel(*model), ThinkingLevel: levelCopy})
		}
	}
	return scoped
}

func ScopePatternsSelectReference(patterns []string, provider, modelID string, available, all []types.Model) bool {
	candidates := append([]types.Model(nil), available...)
	found := false
	for i := range candidates {
		if candidates[i].Provider == provider && candidates[i].ID == modelID {
			found = true
			break
		}
	}
	if !found {
		var reference *types.Model
		for i := range all {
			if all[i].Provider == provider && all[i].ID == modelID {
				model := cloneModel(all[i])
				reference = &model
				break
			}
		}
		if reference == nil {
			reference = BuildFallbackModel(provider, modelID, all)
		}
		if reference == nil {
			return false
		}
		candidates = append(candidates, *reference)
	}
	for _, scoped := range ResolveModelScopeFromModels(patterns, candidates) {
		if scoped.Model.Provider == provider && scoped.Model.ID == modelID {
			return true
		}
	}
	return false
}

func ResolveCLIModel(cliProvider *string, cliModel string, all []types.Model) ResolveCLIModelResult {
	result := ResolveCLIModelResult{}
	if len(all) == 0 {
		message := "No models available. Check your installation or add models to models.json."
		result.Error = &message
		return result
	}
	var provider *string
	if cliProvider != nil {
		for i := range all {
			if strings.EqualFold(all[i].Provider, *cliProvider) {
				canonical := all[i].Provider
				provider = &canonical
				break
			}
		}
		if provider == nil {
			message := fmt.Sprintf("Unknown provider %q. Use \"beehive model list\" to see available providers/models.", *cliProvider)
			result.Error = &message
			return result
		}
	}
	pattern := cliModel
	inferredProvider := false
	if provider == nil {
		if slash := strings.IndexByte(cliModel, '/'); slash >= 0 {
			maybeProvider := cliModel[:slash]
			for i := range all {
				if strings.EqualFold(all[i].Provider, maybeProvider) {
					canonical := all[i].Provider
					provider = &canonical
					pattern = cliModel[slash+1:]
					inferredProvider = true
					break
				}
			}
		}
	}
	if provider == nil {
		lower := strings.ToLower(cliModel)
		for i := range all {
			if strings.ToLower(all[i].ID) == lower || strings.ToLower(all[i].Provider+"/"+all[i].ID) == lower {
				model := cloneModel(all[i])
				result.Model = &model
				return result
			}
		}
	}
	if provider != nil && cliProvider != nil {
		prefix := *provider + "/"
		if len(pattern) >= len(prefix) && strings.EqualFold(pattern[:len(prefix)], prefix) {
			pattern = pattern[len(prefix):]
		}
	}
	candidates := make([]types.Model, 0, len(all))
	for i := range all {
		if provider == nil || all[i].Provider == *provider {
			candidates = append(candidates, cloneModel(all[i]))
		}
	}
	parsed := parseModelPattern(pattern, candidates, true)
	if parsed.model != nil {
		model := cloneModel(*parsed.model)
		result.Model = &model
		result.ThinkingLevel = parsed.thinkingLevel
		result.Warning = parsed.warning
		return result
	}
	if inferredProvider {
		lower := strings.ToLower(cliModel)
		for i := range all {
			if strings.ToLower(all[i].ID) == lower || strings.ToLower(all[i].Provider+"/"+all[i].ID) == lower {
				model := cloneModel(all[i])
				result.Model = &model
				return result
			}
		}
		fallback := parseModelPattern(cliModel, all, true)
		if fallback.model != nil {
			model := cloneModel(*fallback.model)
			result.Model = &model
			result.ThinkingLevel = fallback.thinkingLevel
			result.Warning = fallback.warning
			return result
		}
	}
	if provider != nil {
		if fallback := BuildFallbackModel(*provider, pattern, all); fallback != nil {
			warning := fmt.Sprintf("Model %q not found for provider %q. Using custom model id.", pattern, *provider)
			if parsed.warning != nil {
				warning = *parsed.warning + " " + warning
			}
			result.Model = fallback
			result.Warning = &warning
			return result
		}
	}
	display := cliModel
	if provider != nil {
		display = *provider + "/" + pattern
	}
	message := fmt.Sprintf("Model %q not found. Use \"beehive model list\" to see available models.", display)
	result.Error = &message
	return result
}

func FailoverCandidates(current *types.Model, available []types.Model) []types.Model {
	if current == nil {
		return nil
	}
	var candidates []types.Model
	providers := make(map[string]bool)
	for _, model := range available {
		if model.ID != current.ID || model.Provider == current.Provider || providers[model.Provider] {
			continue
		}
		providers[model.Provider] = true
		candidates = append(candidates, model)
	}
	currentPosition := -1
	for i := range available {
		if available[i].Provider == current.Provider {
			currentPosition = i
			break
		}
	}
	if currentPosition >= 0 {
		providerPosition := make(map[string]int)
		for i := range available {
			if _, ok := providerPosition[available[i].Provider]; !ok {
				providerPosition[available[i].Provider] = i
			}
		}
		sort.SliceStable(candidates, func(i, j int) bool {
			position := func(provider string) int {
				value := providerPosition[provider]
				if value <= currentPosition {
					value += len(available)
				}
				return value
			}
			return position(candidates[i].Provider) < position(candidates[j].Provider)
		})
	}
	for i := range candidates {
		candidates[i] = cloneModel(candidates[i])
	}
	return candidates
}

func FindInitialModel(options InitialModelOptions) *types.Model {
	if options.CLIProvider != nil && options.CLIModel != nil {
		return ResolveCLIModel(options.CLIProvider, *options.CLIModel, options.AllModels).Model
	}
	if len(options.ScopedModels) > 0 && !options.IsContinuing {
		if options.DefaultProvider != nil && options.DefaultModelID != nil {
			for i := range options.ScopedModels {
				scoped := &options.ScopedModels[i]
				if scoped.Model.Provider == *options.DefaultProvider && scoped.Model.ID == *options.DefaultModelID {
					model := cloneModel(scoped.Model)
					return &model
				}
			}
		}
		model := cloneModel(options.ScopedModels[0].Model)
		return &model
	}
	if options.DefaultProvider != nil && options.DefaultModelID != nil {
		for i := range options.AvailableModels {
			model := &options.AvailableModels[i]
			if model.Provider == *options.DefaultProvider && model.ID == *options.DefaultModelID {
				cloned := cloneModel(*model)
				return &cloned
			}
		}
		if model := BuildFallbackModel(*options.DefaultProvider, *options.DefaultModelID, options.AvailableModels); model != nil {
			return model
		}
	}
	if model := FindPreferredDefaultModel(options.AvailableModels); model != nil {
		cloned := cloneModel(*model)
		return &cloned
	}
	if len(options.AvailableModels) > 0 {
		model := cloneModel(options.AvailableModels[0])
		return &model
	}
	return nil
}
