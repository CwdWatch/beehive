package cli

import (
	"github.com/csmoke66/beehive/internal/core"
)

// CliClientSettings exposes persisted settings to headless/client surfaces.
type CliClientSettings struct{ Cwd, AgentDir string }

func NewCliClientSettings(cwd, agentDir string) *CliClientSettings {
	return &CliClientSettings{Cwd: cwd, AgentDir: agentDir}
}
func (s *CliClientSettings) manager() *core.SettingsManager {
	return core.NewSettingsManager(core.NewFileSettingsStorage(s.Cwd, s.AgentDir))
}
func (s *CliClientSettings) ShowImages() bool             { return s.manager().GetShowImages() }
func (s *CliClientSettings) SetShowImages(v bool) error   { return s.manager().SetShowImages(v) }
func (s *CliClientSettings) QuietStartup() bool           { return s.manager().GetQuietStartup() }
func (s *CliClientSettings) SetQuietStartup(v bool) error { return s.manager().SetQuietStartup(v) }
func (s *CliClientSettings) EditorPaddingX() uint64       { return s.manager().GetEditorPaddingX() }
func (s *CliClientSettings) SetEditorPaddingX(v uint64) error {
	return s.manager().SetEditorPaddingX(v)
}
func (s *CliClientSettings) AutocompleteMaxVisible() uint64 {
	return s.manager().GetAutocompleteMaxVisible()
}
func (s *CliClientSettings) SetAutocompleteMaxVisible(v uint64) error {
	return s.manager().SetAutocompleteMaxVisible(v)
}
func (s *CliClientSettings) EnableSkillCommands() bool { return s.manager().GetEnableSkillCommands() }
func (s *CliClientSettings) SetEnableSkillCommands(v bool) error {
	return s.manager().SetEnableSkillCommands(v)
}
func (s *CliClientSettings) EnableBuiltinSkills() bool { return s.manager().GetEnableBuiltinSkills() }
func (s *CliClientSettings) SetEnableBuiltinSkills(v bool) error {
	return s.manager().SetEnableBuiltinSkills(v)
}
func (s *CliClientSettings) ShowHardwareCursor() bool { return s.manager().GetShowHardwareCursor() }
func (s *CliClientSettings) SetShowHardwareCursor(v bool) error {
	return s.manager().SetShowHardwareCursor(v)
}
func (s *CliClientSettings) EmojiShortcodes() bool { return s.manager().GetEmojiShortcodes() }
func (s *CliClientSettings) SetEmojiShortcodes(v bool) error {
	return s.manager().SetEmojiShortcodes(v)
}
func (s *CliClientSettings) TelemetryEnabled() bool { return s.manager().GetTelemetryEnabled() }
func (s *CliClientSettings) SetTelemetryEnabled(v bool) error {
	return s.manager().SetTelemetryEnabled(v)
}
func (s *CliClientSettings) ShowTerminalProgress() bool { return s.manager().GetShowTerminalProgress() }
func (s *CliClientSettings) SetShowTerminalProgress(v bool) error {
	return s.manager().SetShowTerminalProgress(v)
}
func (s *CliClientSettings) ImageAutoResize() bool { return s.manager().GetImageAutoResize() }
func (s *CliClientSettings) SetImageAutoResize(v bool) error {
	return s.manager().SetImageAutoResize(v)
}
func (s *CliClientSettings) BlockImages() bool           { return s.manager().GetBlockImages() }
func (s *CliClientSettings) SetBlockImages(v bool) error { return s.manager().SetBlockImages(v) }

func (s *CliClientSettings) ClearOnShrink() bool           { return s.manager().GetClearOnShrink() }
func (s *CliClientSettings) SetClearOnShrink(v bool) error { return s.manager().SetClearOnShrink(v) }
func (s *CliClientSettings) IdleEvictionMinutes() string   { return s.manager().GetIdleEvictionMinutes() }
func (s *CliClientSettings) SetIdleEvictionMinutes(v string) error {
	return s.manager().SetIdleEvictionMinutes(v)
}
func (s *CliClientSettings) MermaidRenderingMode() string {
	return s.manager().GetMermaidRenderingMode()
}
func (s *CliClientSettings) SetMermaidRenderingMode(v string) error {
	return s.manager().SetMermaidRenderingMode(v)
}
func (s *CliClientSettings) TreeFilterMode() string { return s.manager().GetTreeFilterMode() }
func (s *CliClientSettings) SetTreeFilterMode(v string) error {
	return s.manager().SetTreeFilterMode(v)
}
func (s *CliClientSettings) ChatDetail() string           { return s.manager().GetChatDetail() }
func (s *CliClientSettings) SetChatDetail(v string) error { return s.manager().SetChatDetail(v) }
func (s *CliClientSettings) HarnessRefinements() bool     { return s.manager().GetHarnessRefinements() }
func (s *CliClientSettings) SetHarnessRefinements(v bool) error {
	return s.manager().SetHarnessRefinements(v)
}
func (s *CliClientSettings) FactoryEnabled() bool           { return s.manager().GetFactoryEnabled() }
func (s *CliClientSettings) SetFactoryEnabled(v bool) error { return s.manager().SetFactoryEnabled(v) }
func (s *CliClientSettings) WarningsAnthropicExtraUsage() bool {
	return s.manager().GetWarningsAnthropicExtraUsage()
}
func (s *CliClientSettings) SetWarningsAnthropicExtraUsage(v bool) error {
	return s.manager().SetWarningsAnthropicExtraUsage(v)
}
func (s *CliClientSettings) ImageModel() *string { return s.manager().GetImageModel() }

func (s *CliClientSettings) SetShowTerminalProgress(v bool) error {
	return s.manager().SetShowTerminalProgress(v)
}
func (s *CliClientSettings) ImageAutoResize() bool { return s.manager().GetImageAutoResize() }
func (s *CliClientSettings) SetImageAutoResize(v bool) error {
	return s.manager().SetImageAutoResize(v)
}
func (s *CliClientSettings) BlockImages() bool           { return s.manager().GetBlockImages() }
func (s *CliClientSettings) SetBlockImages(v bool) error { return s.manager().SetBlockImages(v) }
func (s *CliClientSettings) SetEnableBuiltinSkills(v bool) error {
	return s.manager().SetEnableBuiltinSkills(v)
}
func (s *CliClientSettings) SetShowHardwareCursor(v bool) error {
	return s.manager().SetShowHardwareCursor(v)
}
func (s *CliClientSettings) SetEmojiShortcodes(v bool) error {
	return s.manager().SetEmojiShortcodes(v)
}
func (s *CliClientSettings) SetTelemetryEnabled(v bool) error {
	return s.manager().SetTelemetryEnabled(v)
}
