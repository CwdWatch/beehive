package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const (
	AnswerPreviewMaxChars = 160
	LabelMaxChars         = 200
	AnswerTextMaxChars    = 65536
	textEllipsis          = "..."
)

func CompactRLMText(text string) string {
	return CapText(strings.Join(strings.Fields(text), " "), AnswerPreviewMaxChars)
}
func RLMChildLabel(prompt string) string {
	collapsed := strings.Join(strings.Fields(prompt), " ")
	if collapsed == "" {
		collapsed = "child agent"
	}
	return CapText(collapsed, LabelMaxChars)
}
func CapText(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	if max <= len([]rune(textEllipsis)) {
		return string([]rune(textEllipsis)[:max])
	}
	return strings.TrimRightFunc(string(runes[:max-len(textEllipsis)]), unicode.IsSpace) + textEllipsis
}
func ResolveChildCWD(sessionCWD, requested, operation string) (string, error) {
	if requested == "" {
		return sessionCWD, nil
	}
	joined := requested
	if !filepath.IsAbs(requested) {
		joined = filepath.Join(sessionCWD, requested)
	}
	resolved, err := filepath.Abs(joined)
	if err == nil {
		resolved, err = filepath.EvalSymlinks(resolved)
	}
	if err != nil {
		return "", fmt.Errorf("%s cwd %s is not a directory", operation, joined)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s cwd %s is not a directory", operation, joined)
	}
	return resolved, nil
}

const modelErrorSuggestionLimit = 3

// DiscoverableModels returns authenticated catalog entries admitted by the effective child policy.
func DiscoverableModels(registry *core.ModelRegistry, allowlist DaemonAllowlist) ([]core.RlmModelInfo, error) {
	if err := requireReadableChildModelPolicy(allowlist); err != nil {
		return nil, err
	}
	if registry == nil {
		return nil, fmt.Errorf("model registry is not configured")
	}
	return eligibleChildModels(registry.GetRlmSearchableModels(), allowlist), nil
}

// ResolveChildModel resolves a requested or inherited child selector and enforces the effective policy.
func ResolveChildModel(registry *core.ModelRegistry, reference, parentModel *string, target string, allowlist DaemonAllowlist) (string, error) {
	model, err := resolveChildModelReference(registry, reference, parentModel, target, allowlist)
	if err != nil {
		return "", err
	}
	if err := requireReadableChildModelPolicy(allowlist); err != nil {
		return "", err
	}
	if err := AssertModelAllowed(allowlist, model); err != nil {
		if allowlist.Kind == AllowlistPatterns || allowlist.Kind == AllowlistSelected {
			return "", fmt.Errorf("%w %s", err, allowedChildModelHint(registry, allowlist))
		}
		return "", err
	}
	return model, nil
}

// ResolveChildModelUnchecked resolves against authenticated models without applying a daemon policy.
func ResolveChildModelUnchecked(registry *core.ModelRegistry, reference, parentModel *string, target string) (string, error) {
	return ResolveChildModel(registry, reference, parentModel, target, DaemonAllowlist{Kind: AllowlistUnrestricted})
}

func resolveChildModelReference(registry *core.ModelRegistry, reference, parentModel *string, target string, allowlist DaemonAllowlist) (string, error) {
	if reference == nil {
		if parentModel != nil {
			return *parentModel, nil
		}
		return "", fmt.Errorf("No model selected. Choose one in /settings → Models.")
	}
	trimmedReference := strings.TrimSpace(*reference)
	reference = &trimmedReference
	normalized := strings.ToLower(trimmedReference)
	if parentModel != nil && strings.ToLower(*parentModel) == normalized {
		return *parentModel, nil
	}
	candidates := searchableChildModels(registry)
	if strings.Contains(normalized, "/") {
		for _, model := range candidates {
			selector := childModelSelector(model)
			if strings.ToLower(selector) == normalized {
				return selector, nil
			}
		}
	}
	suffix := "/" + normalized
	shortMatches := make([]string, 0)
	for _, model := range candidates {
		selector := childModelSelector(model)
		if strings.HasSuffix(strings.ToLower(selector), suffix) {
			shortMatches = append(shortMatches, selector)
		}
	}
	ambiguous := false
	if len(shortMatches) == 1 {
		return shortMatches[0], nil
	}
	if len(shortMatches) > 1 {
		var allowed []string
		for _, selector := range shortMatches {
			if allowlist.Allows(selector) {
				allowed = append(allowed, selector)
			}
		}
		if len(allowed) == 1 {
			return allowed[0], nil
		}
		ambiguous = len(allowed) > 1
	}
	if !ambiguous && parentModel != nil && strings.HasSuffix(strings.ToLower(*parentModel), suffix) {
		return *parentModel, nil
	}
	if err := requireReadableChildModelPolicy(allowlist); err != nil {
		return "", err
	}
	if allowlist.Kind == AllowlistPatterns || allowlist.Kind == AllowlistSelected {
		return "", fmt.Errorf("Requested %s model %q cannot be selected. %s", target, *reference, allowedChildModelHint(registry, allowlist))
	}
	eligible := eligibleChildModels(candidates, allowlist)
	return "", unavailableChildModelError(*reference, target, eligible)
}

func requireReadableChildModelPolicy(allowlist DaemonAllowlist) error {
	if allowlist.Kind == AllowlistUnreadable {
		return fmt.Errorf("The daemon model allowlist could not be read (%s); refusing child model selection. Fix settings.json and retry.", allowlist.Reason)
	}
	return nil
}

func searchableChildModels(registry *core.ModelRegistry) []types.Model {
	if registry == nil {
		return nil
	}
	return registry.GetRlmSearchableModels()
}

func eligibleChildModels(models []types.Model, allowlist DaemonAllowlist) []core.RlmModelInfo {
	eligible := make([]core.RlmModelInfo, 0, len(models))
	for _, model := range models {
		if allowlist.AllowsModel(model.Provider, model.ID) {
			eligible = append(eligible, core.RlmModelInfo{Provider: model.Provider, ID: model.ID, Name: model.Name})
		}
	}
	return eligible
}

func childModelSelector(model types.Model) string {
	return model.Provider + "/" + model.ID
}

func allowedChildModelHint(registry *core.ModelRegistry, allowlist DaemonAllowlist) string {
	choices := make([]string, 0)
	for _, model := range searchableChildModels(registry) {
		if allowlist.AllowsModel(model.Provider, model.ID) {
			choices = append(choices, childModelSelector(model))
		}
	}
	sort.Strings(choices)
	unique := choices[:0]
	for _, choice := range choices {
		if len(unique) == 0 || unique[len(unique)-1] != choice {
			unique = append(unique, choice)
		}
	}
	if len(unique) == 0 {
		return "No allowed models are available with the current credentials."
	}
	return "Allowed models: " + strings.Join(unique, ", ") + "."
}

func unavailableChildModelError(reference, target string, candidates []core.RlmModelInfo) error {
	base := fmt.Sprintf("Requested %s model %q is unavailable, unauthenticated, or expired", target, reference)
	hint := `selectors use the form "provider/model-id" (e.g. "test-provider/z-ai/glm-5.3")`
	matches := core.FindRlmModelMatches(reference, candidates, modelErrorSuggestionLimit)
	if len(matches) == 0 {
		return fmt.Errorf("%s; %s", base, hint)
	}
	selectors := make([]string, len(matches))
	for i, match := range matches {
		selectors[i] = fmt.Sprintf("%q", match.Selector)
	}
	return fmt.Errorf("%s; %s; close matches: %s", base, hint, strings.Join(selectors, ", "))
}

// AssertThinkingSupported rejects a known model's unsupported thinking level; unknown scripted models pass.
func AssertThinkingSupported(registry *core.ModelRegistry, level *string, selector string) error {
	if level == nil {
		return nil
	}
	provider, id, ok := strings.Cut(selector, "/")
	if !ok || registry == nil {
		return nil
	}
	var model *types.Model
	for _, candidate := range registry.GetRlmSearchableModels() {
		if candidate.Provider == provider && candidate.ID == id {
			candidate := candidate
			model = &candidate
			break
		}
	}
	if model == nil {
		return nil
	}
	requested := types.ThinkingLevelFromStr(*level)
	if requested == nil {
		return nil
	}
	for _, supported := range types.GetSupportedThinkingLevels(model) {
		if supported == *requested {
			return nil
		}
	}
	levels := make([]string, 0)
	for _, supported := range types.GetSupportedThinkingLevels(model) {
		levels = append(levels, supported.WireName())
	}
	return fmt.Errorf("Requested thinking level %q is not supported by model %q; supported levels: %s", *level, selector, strings.Join(levels, ", "))
}
