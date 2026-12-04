package cli

import (
	"fmt"
	"github.com/csmoke66/beehive/internal/core"
	"os"
	"path/filepath"
)

type ConfigRowKind uint8

const (
	ConfigGroupRow ConfigRowKind = iota
	ConfigSubgroupRow
	ConfigItemRow
)

type ConfigRow struct {
	Kind                        ConfigRowKind
	Key, Label, TypeLabel, Path string
	Checked                     bool
}

// RunConfig resolves resource settings and presents the inventory as plain text.
// The Rust command opens an interactive TUI selector; this Go port deliberately
// keeps the same resolution and row model without introducing a terminal UI.
func RunConfig() int {
	cwd, e := os.Getwd()
	if e != nil {
		cwd = "."
	}
	agentDir := GetAgentDir()
	if agentDir == "" {
		fmt.Fprintln(os.Stderr, "Error: HOME or BEEHIVE_CODING_AGENT_DIR is required for agent settings")
		return 1
	}
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(cwd, agentDir))
	for _, settingErr := range settings.Errors() {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", settingErr.Message)
	}
	manager := core.NewPackageManager(cwd, agentDir, settings)
	resolved, e := manager.Resolve()
	if e != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", e)
		return 1
	}
	groups := core.BuildResourceGroups(resolved)
	rows := selectorRows(groups)
	if len(rows) == 0 {
		fmt.Println("No skills or prompt templates are configured.")
		return 0
	}
	for _, row := range rows {
		switch row.Kind {
		case ConfigGroupRow:
			fmt.Printf("\n%s\n", row.Label)
		case ConfigSubgroupRow:
			fmt.Printf("  %s\n", row.Label)
		case ConfigItemRow:
			check := "[ ]"
			if row.Checked {
				check = "[x]"
			}
			fmt.Printf("    %s %s (%s)\n      %s\n", check, row.Label, row.TypeLabel, row.Path)
		}
	}
	return 0
}

// selectorRows preserves the resource-group hierarchy and item index used by
// the Rust selector's toggle callback.
func selectorRows(groups []core.ResourceGroup) []ConfigRow {
	var rows []ConfigRow
	index := 0
	for _, group := range groups {
		rows = append(rows, ConfigRow{Kind: ConfigGroupRow, Label: group.Label})
		for _, subgroup := range group.Subgroups {
			rows = append(rows, ConfigRow{Kind: ConfigSubgroupRow, Label: subgroup.Label})
			for _, item := range subgroup.Items {
				typeLabel := "Prompts"
				if item.ResourceType == core.SkillsResource {
					typeLabel = "Skills"
				}
				rows = append(rows, ConfigRow{Kind: ConfigItemRow, Key: fmt.Sprint(index), Label: item.DisplayName, Checked: item.Enabled, TypeLabel: typeLabel, Path: item.Path})
				index++
			}
		}
	}
	return rows
}
