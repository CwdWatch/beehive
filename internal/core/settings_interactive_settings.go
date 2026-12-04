package core

func (m *SettingsManager) GetQuietStartup() bool {
	return m.merged.quietStartup != nil && *m.merged.quietStartup
}
func (m *SettingsManager) SetQuietStartup(v bool) error {
	m.global.quietStartup = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("quietStartup")
}
func (m *SettingsManager) GetEditorPaddingX() uint64 {
	if m.merged.editorPaddingX == nil {
		return 0
	}
	return *m.merged.editorPaddingX
}
func (m *SettingsManager) SetEditorPaddingX(v uint64) error {
	if v > 3 {
		v = 3
	}
	m.global.editorPaddingX = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("editorPaddingX")
}
func (m *SettingsManager) GetAutocompleteMaxVisible() uint64 {
	if m.merged.autocompleteMaxVisible == nil {
		return 5
	}
	return *m.merged.autocompleteMaxVisible
}
func (m *SettingsManager) SetAutocompleteMaxVisible(v uint64) error {
	if v < 3 {
		v = 3
	}
	if v > 20 {
		v = 20
	}
	m.global.autocompleteMaxVisible = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("autocompleteMaxVisible")
}
func (m *SettingsManager) GetEnableSkillCommands() bool {
	return m.merged.enableSkillCommands == nil || *m.merged.enableSkillCommands
}
func (m *SettingsManager) SetEnableSkillCommands(v bool) error {
	m.global.enableSkillCommands = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("enableSkillCommands")
}

func (m *SettingsManager) GetWebSearchProvider() WebSearchProvider {
	if m.global.webSearchProvider == nil {
		return WebSearchProviderSerper
	}
	return *m.global.webSearchProvider
}
func (m *SettingsManager) SetWebSearchProvider(v WebSearchProvider) error {
	m.global.webSearchProvider = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("webSearchProvider")
}
func (m *SettingsManager) GetCompactionRemote() bool {
	return m.merged.compaction == nil || m.merged.compaction.Remote == nil || *m.merged.compaction.Remote
}
func (m *SettingsManager) GetClearOnShrink() bool {
	return m.merged.terminal != nil && m.merged.terminal.ClearOnShrink != nil && *m.merged.terminal.ClearOnShrink
}
func (m *SettingsManager) SetClearOnShrink(v bool) error {
	m.global.terminal = getTerminal(m.global.terminal)
	m.global.terminal.ClearOnShrink = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("terminal.clearOnShrink")
}
func (m *SettingsManager) GetShowTerminalProgress() bool {
	return m.merged.terminal != nil && m.merged.terminal.ShowTerminalProgress != nil && *m.merged.terminal.ShowTerminalProgress
}
func (m *SettingsManager) SetShowTerminalProgress(v bool) error {
	m.global.terminal = getTerminal(m.global.terminal)
	m.global.terminal.ShowTerminalProgress = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("terminal.showTerminalProgress")
}
func (m *SettingsManager) GetImageAutoResize() bool {
	return m.merged.images == nil || m.merged.images.AutoResize == nil || *m.merged.images.AutoResize
}
func (m *SettingsManager) SetImageAutoResize(v bool) error {
	if m.global.images == nil {
		m.global.images = &ImageSettings{}
	}
	m.global.images.AutoResize = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("images.autoResize")
}
func (m *SettingsManager) GetBlockImages() bool {
	return m.merged.images != nil && m.merged.images.BlockImages != nil && *m.merged.images.BlockImages
}
func (m *SettingsManager) SetBlockImages(v bool) error {
	if m.global.images == nil {
		m.global.images = &ImageSettings{}
	}
	m.global.images.BlockImages = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("images.blockImages")
}
func (m *SettingsManager) GetEnableBuiltinSkills() bool {
	return m.merged.enableBuiltinSkills == nil || *m.merged.enableBuiltinSkills
}
func (m *SettingsManager) SetEnableBuiltinSkills(v bool) error {
	m.global.enableBuiltinSkills = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("enableBuiltinSkills")
}
func (m *SettingsManager) GetShowHardwareCursor() bool {
	return m.merged.showHardwareCursor != nil && *m.merged.showHardwareCursor
}
func (m *SettingsManager) SetShowHardwareCursor(v bool) error {
	m.global.showHardwareCursor = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("showHardwareCursor")
}
func (m *SettingsManager) GetEmojiShortcodes() bool {
	return m.merged.emojiShortcodes == nil || *m.merged.emojiShortcodes
}
func (m *SettingsManager) SetEmojiShortcodes(v bool) error {
	m.global.emojiShortcodes = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("emojiShortcodes")
}
func (m *SettingsManager) GetWarningsAnthropicExtraUsage() bool {
	return m.merged.warnings == nil || m.merged.warnings.AnthropicExtraUsage == nil || *m.merged.warnings.AnthropicExtraUsage
}
func (m *SettingsManager) SetWarningsAnthropicExtraUsage(v bool) error {
	if m.global.warnings == nil {
		m.global.warnings = &WarningSettings{}
	}
	m.global.warnings.AnthropicExtraUsage = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("warnings.anthropicExtraUsage")
}
func (m *SettingsManager) SetTreeFilterMode(v string) error {
	m.global.treeFilterMode = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("treeFilterMode")
}
func (m *SettingsManager) GetFactoryEnabled() bool {
	return m.global.factory != nil && m.global.factory.Enabled != nil && *m.global.factory.Enabled
}
func (m *SettingsManager) SetFactoryEnabled(v bool) error {
	if m.global.factory == nil {
		m.global.factory = &FactorySettings{}
	}
	m.global.factory.Enabled = &v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("factory.enabled")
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
func (m *SettingsManager) GetEnabledModels() []string {
	return append([]string(nil), m.global.enabledModels...)
}
func (m *SettingsManager) SetEnabledModels(v []string) error {
	m.global.enabledModels = v
	m.merged = DeepMerge(m.global, m.project)
	return m.save("enabledModels")
}
func getTerminal(v *TerminalSettings) *TerminalSettings {
	if v == nil {
		return &TerminalSettings{}
	}
	return v
}
