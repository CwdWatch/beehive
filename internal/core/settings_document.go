package core

import (
	"encoding/json"

	"github.com/csmoke66/beehive/internal/types"
)

// Settings contains optional settings values, preserving explicit absence.
type Settings struct {
	onboardingShown        *bool
	onboardingCompleted    *bool
	defaultProvider        *string
	defaultModel           *string
	subagentDefaultModel   *string
	recentModels           []string
	auxiliaryModel         *string
	defaultThinkingLevel   *ThinkingLevelSetting
	defaultServiceTier     *string
	rlmMaxDepth            *uint64
	idleEvictionMinutes    *json.RawMessage
	transport              *TransportSetting
	steeringMode           *QueueModeSetting
	followUpMode           *QueueModeSetting
	compaction             *CompactionSettings
	autoRefine             *AutoRefineSettings
	harnessRefinements     *bool
	factory                *FactorySettings
	webServer              *WebServerSettings
	agentInbox             *AgentInboxSettings
	branchSummary          *BranchSummarySettings
	retry                  *RetrySettings
	providerBackupModel    *string
	imageModel             *string
	pythonCellTimeoutMs    *uint64
	autonomous             *AutonomousSettings
	shellPath              *string
	quietStartup           *bool
	shellCommandPrefix     *string
	npmCommand             []string
	mcpServers             *json.RawMessage
	mcpCatalogSources      []string
	packages               []json.RawMessage
	skills                 []string
	prompts                []string
	enableSkillCommands    *bool
	bundledSkills          *BundledSkillsSettings
	webSearchProvider      *WebSearchProvider
	enableBuiltinSkills    *bool
	terminal               *TerminalSettings
	images                 *ImageSettings
	enabledModels          *[]string
	allowedModels          *[]string
	globalSystemPrompts    []GlobalSystemPrompt
	treeFilterMode         *string
	chatDetail             *string
	thinkingBudgets        *ThinkingBudgetsSettings
	editorPaddingX         *uint64
	autocompleteMaxVisible *uint64
	showHardwareCursor     *bool
	emojiShortcodes        *bool
	markdown               *MarkdownSettings
	warnings               *WarningSettings
	sessionDir             *string
	requestTiming          *bool
	Extra                  map[string]json.RawMessage `json:"-"`
	ordered                types.OrderedObject
}
