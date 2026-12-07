package core

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

func (m *SettingsManager) GetQuietStartup() bool {
	return m.merged.quietStartup != nil && *m.merged.quietStartup
}
func (m *SettingsManager) SetQuietStartup(v bool) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.quietStartup = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "quietStartup")
}
func (m *SettingsManager) GetEditorPaddingX() uint64 {
	if m.merged.editorPaddingX == nil {
		return 0
	}
	return *m.merged.editorPaddingX
}
func (m *SettingsManager) SetEditorPaddingX(v uint64) error {
	before := DeepMerge(Settings{}, m.global)
	if v > 3 {
		v = 3
	}
	m.global.editorPaddingX = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "editorPaddingX")
}
func (m *SettingsManager) GetAutocompleteMaxVisible() uint64 {
	if m.merged.autocompleteMaxVisible == nil {
		return 5
	}
	return *m.merged.autocompleteMaxVisible
}
func (m *SettingsManager) SetAutocompleteMaxVisible(v uint64) error {
	before := DeepMerge(Settings{}, m.global)
	if v < 3 {
		v = 3
	}
	if v > 20 {
		v = 20
	}
	m.global.autocompleteMaxVisible = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "autocompleteMaxVisible")
}
func (m *SettingsManager) GetEnableSkillCommands() bool {
	return m.merged.enableSkillCommands == nil || *m.merged.enableSkillCommands
}
func (m *SettingsManager) SetEnableSkillCommands(v bool) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.enableSkillCommands = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "enableSkillCommands")
}

func (m *SettingsManager) GetWebSearchProvider() WebSearchProvider {
	if m.global.webSearchProvider == nil {
		return WebSearchProviderSerper
	}
	return *m.global.webSearchProvider
}
func (m *SettingsManager) SetWebSearchProvider(v WebSearchProvider) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.webSearchProvider = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "webSearchProvider")
}
func (m *SettingsManager) GetCompactionRemote() bool {
	return m.merged.compaction == nil || m.merged.compaction.Remote == nil || *m.merged.compaction.Remote
}
func (m *SettingsManager) GetClearOnShrink() bool {
	return m.merged.terminal != nil && m.merged.terminal.ClearOnShrink != nil && *m.merged.terminal.ClearOnShrink
}
func (m *SettingsManager) SetClearOnShrink(v bool) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.terminal = getTerminal(m.global.terminal)
	m.global.terminal.ClearOnShrink = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "terminal.clearOnShrink")
}
func (m *SettingsManager) GetShowTerminalProgress() bool {
	return m.merged.terminal != nil && m.merged.terminal.ShowTerminalProgress != nil && *m.merged.terminal.ShowTerminalProgress
}
func (m *SettingsManager) SetShowTerminalProgress(v bool) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.terminal = getTerminal(m.global.terminal)
	m.global.terminal.ShowTerminalProgress = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "terminal.showTerminalProgress")
}
func (m *SettingsManager) GetImageAutoResize() bool {
	return m.merged.images == nil || m.merged.images.AutoResize == nil || *m.merged.images.AutoResize
}
func (m *SettingsManager) SetImageAutoResize(v bool) error {
	before := DeepMerge(Settings{}, m.global)
	if m.global.images == nil {
		m.global.images = &ImageSettings{}
	}
	m.global.images.AutoResize = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "images.autoResize")
}
func (m *SettingsManager) GetBlockImages() bool {
	return m.merged.images != nil && m.merged.images.BlockImages != nil && *m.merged.images.BlockImages
}
func (m *SettingsManager) SetBlockImages(v bool) error {
	before := DeepMerge(Settings{}, m.global)
	if m.global.images == nil {
		m.global.images = &ImageSettings{}
	}
	m.global.images.BlockImages = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "images.blockImages")
}
func (m *SettingsManager) GetEnableBuiltinSkills() bool {
	return m.merged.enableBuiltinSkills == nil || *m.merged.enableBuiltinSkills
}
func (m *SettingsManager) SetEnableBuiltinSkills(v bool) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.enableBuiltinSkills = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "enableBuiltinSkills")
}
func (m *SettingsManager) GetShowHardwareCursor() bool {
	return m.merged.showHardwareCursor != nil && *m.merged.showHardwareCursor
}
func (m *SettingsManager) SetShowHardwareCursor(v bool) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.showHardwareCursor = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "showHardwareCursor")
}
func (m *SettingsManager) GetEmojiShortcodes() bool {
	return m.merged.emojiShortcodes == nil || *m.merged.emojiShortcodes
}
func (m *SettingsManager) SetEmojiShortcodes(v bool) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.emojiShortcodes = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "emojiShortcodes")
}
func (m *SettingsManager) GetWarningsAnthropicExtraUsage() bool {
	return m.merged.warnings == nil || m.merged.warnings.AnthropicExtraUsage == nil || *m.merged.warnings.AnthropicExtraUsage
}
func (m *SettingsManager) SetWarningsAnthropicExtraUsage(v bool) error {
	before := DeepMerge(Settings{}, m.global)
	if m.global.warnings == nil {
		m.global.warnings = &WarningSettings{}
	}
	m.global.warnings.AnthropicExtraUsage = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "warnings.anthropicExtraUsage")
}
func (m *SettingsManager) SetTreeFilterMode(v string) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.treeFilterMode = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "treeFilterMode")
}
func (m *SettingsManager) GetFactoryEnabled() bool {
	return m.global.factory != nil && m.global.factory.Enabled != nil && *m.global.factory.Enabled
}
func (m *SettingsManager) SetFactoryEnabled(v bool) error {
	before := DeepMerge(Settings{}, m.global)
	if m.global.factory == nil {
		m.global.factory = &FactorySettings{}
	}
	m.global.factory.Enabled = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "factory.enabled")
}
func (m *SettingsManager) GetWebServerPort() *uint16 {
	if m.global.webServer != nil && m.global.webServer.Enabled != nil && !*m.global.webServer.Enabled {
		return nil
	}
	if m.global.webServer != nil && m.global.webServer.Port != nil {
		return m.global.webServer.Port
	}
	v := uint16(7878)
	return &v
}
func (m *SettingsManager) SetShowImages(v bool) error {
	before := DeepMerge(Settings{}, m.global)
	m.global.terminal = getTerminal(m.global.terminal)
	m.global.terminal.ShowImages = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "terminal.showImages")
}

func (m *SettingsManager) GetIdleEvictionMinutes() string {
	if m.merged.idleEvictionMinutes != nil {
		var value any
		if json.Unmarshal(*m.merged.idleEvictionMinutes, &value) == nil {
			if text, ok := value.(string); ok && (text == "off" || text == "none") {
				return "off"
			}
			if number, ok := value.(float64); ok && !math.IsInf(number, 0) && !math.IsNaN(number) && number > 0 {
				rounded := math.Round(number)
				if math.Abs(number-rounded) < math.Nextafter(1, 2)-1 {
					return strconv.FormatFloat(rounded, 'f', 0, 64)
				}
				return strconv.FormatFloat(number, 'f', -1, 64)
			}
		}
	}
	return strconv.FormatUint(DefaultIdleEvictionMinutes, 10)
}

func (m *SettingsManager) SetIdleEvictionMinutes(value string) error {
	before := DeepMerge(Settings{}, m.global)
	var raw json.RawMessage
	if value == "off" {
		raw = json.RawMessage(`"off"`)
	} else {
		number, err := strconv.ParseFloat(value, 64)
		if err != nil || strings.ContainsAny(value, "xX_") || math.IsNaN(number) || math.IsInf(number, 0) || number <= 0 {
			return fmt.Errorf("Idle eviction minutes must be a positive number or off")
		}
		encoded, err := json.Marshal(number)
		if err != nil {
			return err
		}
		raw = encoded
	}
	m.global.idleEvictionMinutes = &raw
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "idleEvictionMinutes")
}

func (m *SettingsManager) GetMermaidRenderingMode() string {
	if m.merged.markdown == nil || m.merged.markdown.Mermaid == nil {
		return "streaming"
	}
	switch *m.merged.markdown.Mermaid {
	case MermaidRenderingModeOff:
		return "off"
	case MermaidRenderingModeFinal:
		return "final"
	default:
		return "streaming"
	}
}

func (m *SettingsManager) SetMermaidRenderingMode(mode string) error {
	before := DeepMerge(Settings{}, m.global)
	var parsed MermaidRenderingMode
	switch mode {
	case "off":
		parsed = MermaidRenderingModeOff
	case "final":
		parsed = MermaidRenderingModeFinal
	case "streaming":
		parsed = MermaidRenderingModeStreaming
	default:
		return fmt.Errorf("Unknown mermaid rendering mode: %s", mode)
	}
	if m.global.markdown == nil {
		m.global.markdown = &MarkdownSettings{}
	}
	m.global.markdown.Mermaid = &parsed
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "markdown.mermaid")
}

func (m *SettingsManager) SetAllowedModels(models []string) error {
	before := DeepMerge(Settings{}, m.global)
	for _, err := range m.errors {
		if err.Scope == SettingsScopeGlobal {
			return fmt.Errorf("%s", err.Message)
		}
	}
	copy := append([]string{}, models...)
	m.global.allowedModels = &copy
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "allowedModels")
}

func (m *SettingsManager) GetEnabledModels() *[]string {
	if m.merged.enabledModels == nil {
		return nil
	}
	copy := append([]string{}, (*m.merged.enabledModels)...)
	return &copy
}

func (m *SettingsManager) SetEnabledModels(models *[]string) error {
	before := DeepMerge(Settings{}, m.global)
	if models == nil {
		m.global.enabledModels = nil
	} else {
		copy := append([]string{}, (*models)...)
		m.global.enabledModels = &copy
	}
	m.merged = DeepMerge(m.global, m.project)
	return m.save(before, "enabledModels")
}

func getTerminal(v *TerminalSettings) *TerminalSettings {
	if v == nil {
		return &TerminalSettings{}
	}
	return v
}
