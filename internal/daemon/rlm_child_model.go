package daemon

import (
	"fmt"
	"path/filepath"
	"strings"
)

const (
	AnswerPreviewMaxChars = 160
	LabelMaxChars         = 200
	AnswerTextMaxChars    = 65536
	textEllipsis          = "..."
)

func CompactRLMText(text string) string {
	return CapText(strings.Join(strings.Fields(text), " "), AnswerPreviewMaxChars)
}
func RLMChildLabel(prompt string) string {
	collapsed := strings.Join(strings.Fields(prompt), " ")
	if collapsed == "" {
		collapsed = "child agent"
	}
	return CapText(collapsed, LabelMaxChars)
}
func CapText(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	if max <= len([]rune(textEllipsis)) {
		return string([]rune(textEllipsis)[:max])
	}
	return strings.TrimRight(string(runes[:max-len([]rune(textEllipsis))]), " \t\r\n") + textEllipsis
}
func ResolveChildCWD(sessionCWD, requested, operation string) (string, error) {
	if requested == "" {
		return sessionCWD, nil
	}
	joined := filepath.Join(sessionCWD, requested)
	resolved, err := filepath.Abs(joined)
	if err == nil {
		resolved, err = filepath.EvalSymlinks(resolved)
	}
	if err != nil {
		return "", fmt.Errorf("%s cwd %s is not a directory", operation, joined)
	}
	info, err := filepath.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s cwd %s is not a directory", operation, joined)
	}
	return resolved, nil
}
