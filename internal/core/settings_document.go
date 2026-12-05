package core

import (
	"encoding/json"

	"github.com/csmoke66/beehive/internal/types"
)

// Settings contains optional settings values, preserving explicit absence.
type Settings struct {
	onboardingShown        *bool                      `json:"onboardingShown,omitempty"`
	onboardingCompleted    *bool                      `json:"onboardingCompleted,omitempty"`
	defaultProvider        *string                    `json:"defaultProvider,omitempty"`
	defaultModel           *string                    `json:"defaultModel,omitempty"`
	subagentDefaultModel   *string                    `json:"subagentDefaultModel,omitempty"`
	recentModels           []string                   `json:"recentModels,omitempty"`
	auxiliaryModel         *string                    `json:"auxiliaryModel,omitempty"`
	defaultThinkingLevel   *ThinkingLevelSetting      `json:"defaultThinkingLevel,omitempty"`
	defaultServiceTier     *string                    `json:"defaultServiceTier,omitempty"`
	rlmMaxDepth            *uint64                    `json:"rlmMaxDepth,omitempty"`
	idleEvictionMinutes    *json.RawMessage           `json:"idleEvictionMinutes,omitempty"`
	transport              *TransportSetting          `json:"transport,omitempty"`
	steeringMode           *QueueModeSetting          `json:"steeringMode,omitempty"`
	followUpMode           *QueueModeSetting          `json:"followUpMode,omitempty"`
	compaction             *CompactionSettings        `json:"compaction,omitempty"`
	autoRefine             *AutoRefineSettings        `json:"autoRefine,omitempty"`
	harnessRefinements     *bool                      `json:"harnessRefinements,omitempty"`
	factory                *FactorySettings           `json:"factory,omitempty"`
	webServer              *WebServerSettings         `json:"webServer,omitempty"`
	agentInbox             *AgentInboxSettings        `json:"agentInbox,omitempty"`
	telemetry              *TelemetrySettings         `json:"telemetry,omitempty"`
	branchSummary          *BranchSummarySettings     `json:"branchSummary,omitempty"`
	retry                  *RetrySettings             `json:"retry,omitempty"`
	providerBackupModel    *string                    `json:"providerBackupModel,omitempty"`
	imageModel             *string                    `json:"imageModel,omitempty"`
	pythonCellTimeoutMs    *uint64                    `json:"pythonCellTimeoutMs,omitempty"`
	autonomous             *AutonomousSettings        `json:"autonomous,omitempty"`
	shellPath              *string                    `json:"shellPath,omitempty"`
	quietStartup           *bool                      `json:"quietStartup,omitempty"`
	shellCommandPrefix     *string                    `json:"shellCommandPrefix,omitempty"`
	npmCommand             []string                   `json:"npmCommand,omitempty"`
	mcpServers             *json.RawMessage           `json:"mcpServers,omitempty"`
	mcpCatalogSources      []string                   `json:"mcpCatalogSources,omitempty"`
	packages               []json.RawMessage          `json:"packages,omitempty"`
	skills                 []string                   `json:"skills,omitempty"`
	prompts                []string                   `json:"prompts,omitempty"`
	enableSkillCommands    *bool                      `json:"enableSkillCommands,omitempty"`
	bundledSkills          *BundledSkillsSettings     `json:"bundledSkills,omitempty"`
	webSearchProvider      *WebSearchProvider         `json:"webSearchProvider,omitempty"`
	enableBuiltinSkills    *bool                      `json:"enableBuiltinSkills,omitempty"`
	terminal               *TerminalSettings          `json:"terminal,omitempty"`
	images                 *ImageSettings             `json:"images,omitempty"`
	enabledModels          *[]string                  `json:"enabledModels,omitempty"`
	allowedModels          *[]string                  `json:"allowedModels,omitempty"`
	treeFilterMode         *string                    `json:"treeFilterMode,omitempty"`
	chatDetail             *string                    `json:"chatDetail,omitempty"`
	thinkingBudgets        *ThinkingBudgetsSettings   `json:"thinkingBudgets,omitempty"`
	editorPaddingX         *uint64                    `json:"editorPaddingX,omitempty"`
	autocompleteMaxVisible *uint64                    `json:"autocompleteMaxVisible,omitempty"`
	showHardwareCursor     *bool                      `json:"showHardwareCursor,omitempty"`
	emojiShortcodes        *bool                      `json:"emojiShortcodes,omitempty"`
	markdown               *MarkdownSettings          `json:"markdown,omitempty"`
	warnings               *WarningSettings           `json:"warnings,omitempty"`
	sessionDir             *string                    `json:"sessionDir,omitempty"`
	requestTiming          *bool                      `json:"requestTiming,omitempty"`
	Extra                  map[string]json.RawMessage `json:"-"`
	ordered                types.OrderedObject
}
