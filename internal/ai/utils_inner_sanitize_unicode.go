package ai

// SanitizeSurrogates mirrors Rust's UTF-8 identity semantics for strings.
func SanitizeSurrogates(text string) string { return text }
