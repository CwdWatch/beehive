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
