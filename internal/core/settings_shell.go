package core

// ShellPathOverride returns a copy of the configured shell path, if present.
func (s Settings) ShellPathOverride() *string {
	if s.shellPath == nil {
		return nil
	}
	value := *s.shellPath
	return &value
}

// ShellCommandPrefixOverride returns a copy of the configured shell prefix, if present.
func (s Settings) ShellCommandPrefixOverride() *string {
	if s.shellCommandPrefix == nil {
		return nil
	}
	value := *s.shellCommandPrefix
	return &value
}
