package core

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

type settingsWire struct {
	OnboardingShown        *bool                    `json:"onboardingShown,omitempty"`
	OnboardingCompleted    *bool                    `json:"onboardingCompleted,omitempty"`
	DefaultProvider        *string                  `json:"defaultProvider,omitempty"`
	DefaultModel           *string                  `json:"defaultModel,omitempty"`
	SubagentDefaultModel   *string                  `json:"subagentDefaultModel,omitempty"`
	RecentModels           []string                 `json:"recentModels,omitempty"`
	AuxiliaryModel         *string                  `json:"auxiliaryModel,omitempty"`
	DefaultThinkingLevel   *ThinkingLevelSetting    `json:"defaultThinkingLevel,omitempty"`
	DefaultServiceTier     *string                  `json:"defaultServiceTier,omitempty"`
	RlmMaxDepth            *uint64                  `json:"rlmMaxDepth,omitempty"`
	IdleEvictionMinutes    *json.RawMessage         `json:"idleEvictionMinutes,omitempty"`
	Transport              *TransportSetting        `json:"transport,omitempty"`
	SteeringMode           *QueueModeSetting        `json:"steeringMode,omitempty"`
	FollowUpMode           *QueueModeSetting        `json:"followUpMode,omitempty"`
	Compaction             *CompactionSettings      `json:"compaction,omitempty"`
	AutoRefine             *AutoRefineSettings      `json:"autoRefine,omitempty"`
	HarnessRefinements     *bool                    `json:"harnessRefinements,omitempty"`
	Factory                *FactorySettings         `json:"factory,omitempty"`
	WebServer              *WebServerSettings       `json:"webServer,omitempty"`
	AgentInbox             *AgentInboxSettings      `json:"agentInbox,omitempty"`
	BranchSummary          *BranchSummarySettings   `json:"branchSummary,omitempty"`
	Retry                  *RetrySettings           `json:"retry,omitempty"`
	ProviderBackupModel    *string                  `json:"providerBackupModel,omitempty"`
	ImageModel             *string                  `json:"imageModel,omitempty"`
	PythonCellTimeoutMs    *uint64                  `json:"pythonCellTimeoutMs,omitempty"`
	Autonomous             *AutonomousSettings      `json:"autonomous,omitempty"`
	ShellPath              *string                  `json:"shellPath,omitempty"`
	QuietStartup           *bool                    `json:"quietStartup,omitempty"`
	ShellCommandPrefix     *string                  `json:"shellCommandPrefix,omitempty"`
	NpmCommand             []string                 `json:"npmCommand,omitempty"`
	McpServers             *json.RawMessage         `json:"mcpServers,omitempty"`
	McpCatalogSources      []string                 `json:"mcpCatalogSources,omitempty"`
	Packages               []json.RawMessage        `json:"packages,omitempty"`
	Skills                 []string                 `json:"skills,omitempty"`
	Prompts                []string                 `json:"prompts,omitempty"`
	EnableSkillCommands    *bool                    `json:"enableSkillCommands,omitempty"`
	BundledSkills          *BundledSkillsSettings   `json:"bundledSkills,omitempty"`
	WebSearchProvider      *WebSearchProvider       `json:"webSearchProvider,omitempty"`
	EnableBuiltinSkills    *bool                    `json:"enableBuiltinSkills,omitempty"`
	Terminal               *TerminalSettings        `json:"terminal,omitempty"`
	Images                 *ImageSettings           `json:"images,omitempty"`
	EnabledModels          *[]string                `json:"enabledModels,omitempty"`
	AllowedModels          *[]string                `json:"allowedModels,omitempty"`
	GlobalSystemPrompts    []GlobalSystemPrompt     `json:"globalSystemPrompts,omitempty"`
	TreeFilterMode         *string                  `json:"treeFilterMode,omitempty"`
	ChatDetail             *string                  `json:"chatDetail,omitempty"`
	ThinkingBudgets        *ThinkingBudgetsSettings `json:"thinkingBudgets,omitempty"`
	EditorPaddingX         *uint64                  `json:"editorPaddingX,omitempty"`
	AutocompleteMaxVisible *uint64                  `json:"autocompleteMaxVisible,omitempty"`
	ShowHardwareCursor     *bool                    `json:"showHardwareCursor,omitempty"`
	EmojiShortcodes        *bool                    `json:"emojiShortcodes,omitempty"`
	Markdown               *MarkdownSettings        `json:"markdown,omitempty"`
	Warnings               *WarningSettings         `json:"warnings,omitempty"`
	SessionDir             *string                  `json:"sessionDir,omitempty"`
	RequestTiming          *bool                    `json:"requestTiming,omitempty"`
}

func (s Settings) MarshalJSON() ([]byte, error) {
	wire := settingsWire{
		OnboardingShown:        s.onboardingShown,
		OnboardingCompleted:    s.onboardingCompleted,
		DefaultProvider:        s.defaultProvider,
		DefaultModel:           s.defaultModel,
		SubagentDefaultModel:   s.subagentDefaultModel,
		RecentModels:           s.recentModels,
		AuxiliaryModel:         s.auxiliaryModel,
		DefaultThinkingLevel:   s.defaultThinkingLevel,
		DefaultServiceTier:     s.defaultServiceTier,
		RlmMaxDepth:            s.rlmMaxDepth,
		IdleEvictionMinutes:    s.idleEvictionMinutes,
		Transport:              s.transport,
		SteeringMode:           s.steeringMode,
		FollowUpMode:           s.followUpMode,
		Compaction:             s.compaction,
		AutoRefine:             s.autoRefine,
		HarnessRefinements:     s.harnessRefinements,
		Factory:                s.factory,
		WebServer:              s.webServer,
		AgentInbox:             s.agentInbox,
		BranchSummary:          s.branchSummary,
		Retry:                  s.retry,
		ProviderBackupModel:    s.providerBackupModel,
		ImageModel:             s.imageModel,
		PythonCellTimeoutMs:    s.pythonCellTimeoutMs,
		Autonomous:             s.autonomous,
		ShellPath:              s.shellPath,
		QuietStartup:           s.quietStartup,
		ShellCommandPrefix:     s.shellCommandPrefix,
		NpmCommand:             s.npmCommand,
		McpServers:             s.mcpServers,
		McpCatalogSources:      s.mcpCatalogSources,
		Packages:               s.packages,
		Skills:                 s.skills,
		Prompts:                s.prompts,
		EnableSkillCommands:    s.enableSkillCommands,
		BundledSkills:          s.bundledSkills,
		WebSearchProvider:      s.webSearchProvider,
		EnableBuiltinSkills:    s.enableBuiltinSkills,
		Terminal:               s.terminal,
		Images:                 s.images,
		EnabledModels:          s.enabledModels,
		AllowedModels:          s.allowedModels,
		GlobalSystemPrompts:    s.globalSystemPrompts,
		TreeFilterMode:         s.treeFilterMode,
		ChatDetail:             s.chatDetail,
		ThinkingBudgets:        s.thinkingBudgets,
		EditorPaddingX:         s.editorPaddingX,
		AutocompleteMaxVisible: s.autocompleteMaxVisible,
		ShowHardwareCursor:     s.showHardwareCursor,
		EmojiShortcodes:        s.emojiShortcodes,
		Markdown:               s.markdown,
		Warnings:               s.warnings,
		SessionDir:             s.sessionDir,
		RequestTiming:          s.requestTiming,
	}
	wireData, err := json.Marshal(wire)
	if err != nil {
		return nil, err
	}
	var wireObject types.OrderedObject
	if err := json.Unmarshal(wireData, &wireObject); err != nil {
		return nil, err
	}
	for _, emptySlice := range []struct {
		key   string
		empty bool
	}{
		{"recentModels", s.recentModels != nil && len(s.recentModels) == 0},
		{"npmCommand", s.npmCommand != nil && len(s.npmCommand) == 0},
		{"mcpCatalogSources", s.mcpCatalogSources != nil && len(s.mcpCatalogSources) == 0},
		{"packages", s.packages != nil && len(s.packages) == 0},
		{"skills", s.skills != nil && len(s.skills) == 0},
		{"prompts", s.prompts != nil && len(s.prompts) == 0},
	} {
		if emptySlice.empty {
			wireObject.Set(emptySlice.key, json.RawMessage("[]"))
		}
	}
	output := types.NewOrderedObject()
	for _, key := range s.ordered.Keys {
		if value, ok := wireObject.Values[key]; ok {
			output.Set(key, value)
			delete(wireObject.Values, key)
		} else if value, ok := s.Extra[key]; ok {
			output.Set(key, value)
		}
	}
	for _, key := range wireObject.Keys {
		if value, ok := wireObject.Values[key]; ok {
			output.Set(key, value)
		}
	}
	extraKeys := make([]string, 0, len(s.Extra))
	for key := range s.Extra {
		if _, exists := output.Values[key]; !exists {
			extraKeys = append(extraKeys, key)
		}
	}
	sort.Strings(extraKeys)
	for _, key := range extraKeys {
		output.Set(key, s.Extra[key])
	}
	return json.Marshal(output)
}

// exactSettingsFields removes unknown struct fields before Go's case-insensitive
// decoder can mistake them for known fields. Serde matches names exactly.
func exactSettingsFields(data []byte, typ reflect.Type) ([]byte, error) {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		return data, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return data, nil // Let the regular decoder report a type mismatch.
	}
	known := make(map[string]reflect.Type, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		name := strings.Split(field.Tag.Get("json"), ",")[0]
		if name != "" && name != "-" {
			known[name] = field.Type
		}
	}
	for name, value := range fields {
		fieldType, ok := known[name]
		if !ok {
			delete(fields, name)
			continue
		}
		filtered, err := exactSettingsFields(value, fieldType)
		if err != nil {
			return nil, err
		}
		fields[name] = filtered
	}
	return json.Marshal(fields)
}

func (s *Settings) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, key := range []string{"recentModels", "npmCommand", "mcpCatalogSources", "skills", "prompts", "enabledModels", "allowedModels"} {
		var elements []json.RawMessage
		if raw, ok := fields[key]; ok && json.Unmarshal(raw, &elements) == nil {
			for _, element := range elements {
				if string(element) == "null" {
					return fmt.Errorf("%s: null is not a string", key)
				}
			}
		}
	}
	if raw, ok := fields["mcpServers"]; ok {
		var servers map[string]json.RawMessage
		if err := json.Unmarshal(raw, &servers); err != nil {
			return err
		}
	}
	var wire settingsWire
	wireData, err := exactSettingsFields(data, reflect.TypeOf(wire))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(wireData, &wire); err != nil {
		return err
	}
	*s = Settings{
		onboardingShown:        wire.OnboardingShown,
		onboardingCompleted:    wire.OnboardingCompleted,
		defaultProvider:        wire.DefaultProvider,
		defaultModel:           wire.DefaultModel,
		subagentDefaultModel:   wire.SubagentDefaultModel,
		recentModels:           wire.RecentModels,
		auxiliaryModel:         wire.AuxiliaryModel,
		defaultThinkingLevel:   wire.DefaultThinkingLevel,
		defaultServiceTier:     wire.DefaultServiceTier,
		rlmMaxDepth:            wire.RlmMaxDepth,
		idleEvictionMinutes:    wire.IdleEvictionMinutes,
		transport:              wire.Transport,
		steeringMode:           wire.SteeringMode,
		followUpMode:           wire.FollowUpMode,
		compaction:             wire.Compaction,
		autoRefine:             wire.AutoRefine,
		harnessRefinements:     wire.HarnessRefinements,
		factory:                wire.Factory,
		webServer:              wire.WebServer,
		agentInbox:             wire.AgentInbox,
		branchSummary:          wire.BranchSummary,
		retry:                  wire.Retry,
		providerBackupModel:    wire.ProviderBackupModel,
		imageModel:             wire.ImageModel,
		pythonCellTimeoutMs:    wire.PythonCellTimeoutMs,
		autonomous:             wire.Autonomous,
		shellPath:              wire.ShellPath,
		quietStartup:           wire.QuietStartup,
		shellCommandPrefix:     wire.ShellCommandPrefix,
		npmCommand:             wire.NpmCommand,
		mcpServers:             wire.McpServers,
		mcpCatalogSources:      wire.McpCatalogSources,
		packages:               wire.Packages,
		skills:                 wire.Skills,
		prompts:                wire.Prompts,
		enableSkillCommands:    wire.EnableSkillCommands,
		bundledSkills:          wire.BundledSkills,
		webSearchProvider:      wire.WebSearchProvider,
		enableBuiltinSkills:    wire.EnableBuiltinSkills,
		terminal:               wire.Terminal,
		images:                 wire.Images,
		enabledModels:          wire.EnabledModels,
		allowedModels:          wire.AllowedModels,
		globalSystemPrompts:    wire.GlobalSystemPrompts,
		treeFilterMode:         wire.TreeFilterMode,
		chatDetail:             wire.ChatDetail,
		thinkingBudgets:        wire.ThinkingBudgets,
		editorPaddingX:         wire.EditorPaddingX,
		autocompleteMaxVisible: wire.AutocompleteMaxVisible,
		showHardwareCursor:     wire.ShowHardwareCursor,
		emojiShortcodes:        wire.EmojiShortcodes,
		markdown:               wire.Markdown,
		warnings:               wire.Warnings,
		sessionDir:             wire.SessionDir,
		requestTiming:          wire.RequestTiming,
	}
	var document types.OrderedObject
	if err := json.Unmarshal(data, &document); err != nil {
		return err
	}
	s.ordered = document
	for _, key := range document.Keys {
		if !settingsKnownFields[key] {
			if s.Extra == nil {
				s.Extra = make(map[string]json.RawMessage)
			}
			s.Extra[key] = document.Values[key]
		}
	}
	return nil
}
