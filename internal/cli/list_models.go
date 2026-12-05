package cli

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/daemon"
	"github.com/csmoke66/beehive/internal/types"
)

func RunListModels(search string) int {
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	agentDir := GetAgentDir()
	auth := core.NewFileAuthStorage(agentDir, nil)
	registry := core.NewFileModelRegistry(auth, filepath.Join(agentDir, "models.json"))
	if loadErr := registry.GetError(); loadErr != nil {
		fmt.Fprintf(os.Stderr, "Warning: errors loading models.json:\n%s\n", *loadErr)
	}
	settings := core.NewFileSettingsStorage(cwd, agentDir)
	document, readErr := settings.Read(core.SettingsScopeGlobal)
	policy := daemon.LoadGlobalModelAllowlist(nil, readErr)
	if readErr == nil {
		var bytes []byte
		if document != nil {
			bytes = []byte(*document)
		}
		policy = daemon.LoadGlobalModelAllowlist(bytes, nil)
	}
	if policy.Kind == daemon.AllowlistUnreadable {
		fmt.Fprintf(os.Stderr, "Could not read allowedModels: %s\n", policy.Reason)
		return 1
	}
	models := registry.RefreshAvailableModels()
	if len(models) == 0 {
		fmt.Println(noModelsAvailableMessage())
		return 0
	}
	if policy.Kind != daemon.AllowlistUnrestricted {
		filtered := models[:0]
		for _, model := range models {
			if policy.AllowsModel(model.Provider, model.ID) {
				filtered = append(filtered, model)
			}
		}
		models = filtered
		if len(models) == 0 {
			fmt.Println("No available models match your allowedModels setting.")
			return 0
		}
	}
	if strings.TrimSpace(search) != "" {
		models = fuzzyModels(models, search)
		if len(models) == 0 {
			fmt.Printf("No models matching %q\n", search)
			return 0
		}
	}
	sort.Slice(models, func(i, j int) bool {
		if models[i].Provider == models[j].Provider {
			return models[i].ID < models[j].ID
		}
		return models[i].Provider < models[j].Provider
	})
	printModelTable(models)
	return 0
}

func noModelsAvailableMessage() string {
	docs := filepath.Join("docs")
	return fmt.Sprintf("No models available. Use /login to log into a provider via OAuth or API key. See:\n  %s\n  %s", filepath.Join(docs, "providers.md"), filepath.Join(docs, "models.md"))
}
func fuzzyModels(models []types.Model, query string) []types.Model {
	tokens := strings.Fields(strings.ToLower(query))
	if len(tokens) == 0 {
		return models
	}
	type scored struct {
		model types.Model
		score float64
	}
	matches := make([]scored, 0, len(models))
	for _, model := range models {
		text := strings.ToLower(model.Provider + " " + model.ID)
		total := 0.0
		ok := true
		for _, token := range tokens {
			pos := -1
			prev := -1
			score := 0.0
			for _, r := range token {
				i := strings.IndexRune(text[prev+1:], r)
				if i < 0 {
					ok = false
					break
				}
				pos = prev + 1 + i
				if prev >= 0 {
					score += float64(pos-prev-1) * 2
				}
				if pos == 0 || strings.ContainsRune(" \t-_/.: ", rune(text[pos-1])) {
					score -= 10
				}
				score += float64(pos) * .1
				prev = pos
			}
			if !ok {
				break
			}
			if token == text {
				score -= 100
			}
			total += score
		}
		if ok {
			matches = append(matches, scored{model, total})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].score < matches[j].score })
	out := make([]types.Model, len(matches))
	for i, m := range matches {
		out[i] = m.model
	}
	return out
}
func printModelTable(models []types.Model) {
	headers := []string{"provider", "model", "context", "max-out", "thinking", "images"}
	rows := make([][]string, 0, len(models))
	widths := []int{8, 5, 7, 7, 8, 6}
	for _, m := range models {
		images := "no"
		for _, input := range m.Input {
			if input == types.ModelInput("image") {
				images = "yes"
				break
			}
		}
		thinking := "no"
		if m.Reasoning {
			thinking = "yes"
		}
		row := []string{m.Provider, m.ID, formatModelTokenCount(m.ContextWindow), formatModelTokenCount(m.MaxTokens), thinking, images}
		for i, cell := range row {
			if displayWidth(cell) > widths[i] {
				widths[i] = displayWidth(cell)
			}
		}
		rows = append(rows, row)
	}
	line := func(cells []string) string {
		out := make([]string, len(cells))
		for i, cell := range cells {
			out[i] = cell + strings.Repeat(" ", widths[i]-displayWidth(cell))
		}
		return strings.Join(out, "  ")
	}
	fmt.Println(line(headers))
	for _, row := range rows {
		fmt.Println(line(row))
	}
}
func formatModelTokenCount(n uint64) string {
	if n < 1000 {
		return fmt.Sprint(n)
	}
	divisor, suffix := float64(1000), "K"
	if n >= 1_000_000 {
		divisor, suffix = 1_000_000, "M"
	}
	value := float64(n) / divisor
	if math.Mod(float64(n), divisor) == 0 {
		return fmt.Sprintf("%.0f%s", value, suffix)
	}
	return fmt.Sprintf("%.1f%s", value, suffix)
}

// tokenCount is retained for package callers that use the signed catalog representation.
func tokenCount(n int64) string {
	if n < 0 {
		return fmt.Sprint(n)
	}
	return formatModelTokenCount(uint64(n))
}
