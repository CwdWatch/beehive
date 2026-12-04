package cli

import "strings"

type InitialMessageResult struct{ InitialMessage *string }

func BuildInitialMessage(messages *[]string, fileText, stdinContent *string) InitialMessageResult {
	parts := []string{}
	if stdinContent != nil {
		parts = append(parts, *stdinContent)
	}
	if fileText != nil && *fileText != "" {
		parts = append(parts, *fileText)
	}
	if messages != nil && len(*messages) > 0 {
		parts = append(parts, (*messages)[0])
		*messages = (*messages)[1:]
	}
	if len(parts) == 0 {
		return InitialMessageResult{}
	}
	s := strings.Join(parts, "\n\n")
	return InitialMessageResult{&s}
}
