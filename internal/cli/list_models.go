package cli

import (
	"encoding/json"
	"fmt"
	"math"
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
	data := make([][]string, 0, len(rows))
	widths := []int{8, 5, 7, 7, 8, 6}
	for _, m := range rows {
		images := "no"
		for _, input := range m.Input {
			if input == "image" {
				images = "yes"
				break
			}
		}
		reasoning := "no"
		if m.Reasoning {
			reasoning = "yes"
		}
		row := []string{m.Provider, m.ID, tokenCount(m.Context), tokenCount(m.Max), reasoning, images}
		for i, cell := range row {
			if displayWidth(cell) > widths[i] {
				widths[i] = displayWidth(cell)
			}
		}
		data = append(data, row)
	}
	headers := []string{"provider", "model", "context", "max-out", "thinking", "images"}
	line := func(cells []string) string {
		padded := make([]string, len(cells))
		for i, cell := range cells {
			padded[i] = cell + strings.Repeat(" ", widths[i]-displayWidth(cell))
		}
		return strings.Join(padded, "  ")
	}
	fmt.Println(line(headers))
	for _, row := range data {
		fmt.Println(line(row))
	}
	return 0
}
func tokenCount(n int64) string {
	if n < 1000 {
		return fmt.Sprint(n)
	}
	divisor, suffix := int64(1000), "K"
	if n >= 1_000_000 {
		divisor, suffix = 1_000_000, "M"
	}
	value := float64(n) / float64(divisor)
	if math.Mod(float64(n), float64(divisor)) == 0 {
		return fmt.Sprintf("%.0f%s", value, suffix)
	}
	return fmt.Sprintf("%.1f%s", value, suffix)
}
