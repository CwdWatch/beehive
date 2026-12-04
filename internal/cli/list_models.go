package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type cliModel struct {
	Provider  string   `json:"provider"`
	ID        string   `json:"id"`
	Context   int64    `json:"contextWindow"`
	Max       int64    `json:"maxTokens"`
	Reasoning bool     `json:"reasoning"`
	Input     []string `json:"input"`
}

func RunListModels(search string) int {
	paths := []string{filepath.Join("crates", "bh-models", "catalog", "models.json"), filepath.Join("internal", "models", "models.json")}
	var models []cliModel
	for _, p := range paths {
		b, e := os.ReadFile(p)
		if e == nil && json.Unmarshal(b, &models) == nil {
			break
		}
	}
	if len(models) == 0 {
		fmt.Println("No models available. Use /login to log into a provider via OAuth or API key.")
		return 0
	}
	needle := strings.ToLower(search)
	rows := models[:0]
	for _, m := range models {
		if needle == "" || strings.Contains(strings.ToLower(m.Provider+" "+m.ID), needle) {
			rows = append(rows, m)
		}
	}
	if len(rows) == 0 {
		fmt.Printf("No models matching %q\n", search)
		return 0
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Provider == rows[j].Provider {
			return rows[i].ID < rows[j].ID
		}
		return rows[i].Provider < rows[j].Provider
	})
	fmt.Printf("%-16s  %-32s  %-8s  %-8s  %-8s  %s\n", "PROVIDER", "MODEL", "CONTEXT", "MAX OUT", "THINKING", "IMAGES")
	for _, m := range rows {
		yes, no := "no", "no"
		if m.Reasoning {
			yes = "yes"
		}
		for _, x := range m.Input {
			if x == "image" {
				no = "yes"
			}
		}
		fmt.Printf("%-16s  %-32s  %-8s  %-8s  %-8s  %s\n", m.Provider, m.ID, tokenCount(m.Context), tokenCount(m.Max), yes, no)
	}
	return 0
}
func tokenCount(n int64) string {
	if n <= 0 {
		return "?"
	}
	if n >= 1000000 {
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}
