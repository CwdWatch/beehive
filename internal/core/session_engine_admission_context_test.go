package core

import (
	"context"
	"errors"
	"testing"
)

func TestPromptWithImagesContextRejectsCancelledBeforeAdmission(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	session := &AgentSession{SlashCommands: SlashCommandRegistry{"compact": true}}
	for _, text := range []string{"/compact", "hello"} {
		_, err := session.PromptWithImagesContext(ctx, text, nil, PromptOptions{ReturnAfterAccepted: true})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("prompt %q: error = %v, want context.Canceled", text, err)
		}
	}
}
