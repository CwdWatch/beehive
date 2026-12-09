package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestChildCommandsHonorCanceledContext(t *testing.T) {
	host := NewSupervisorChildSessions(NewSupervisorLink(filepath.Join(t.TempDir(), "missing.sock")), "", "parent", "token")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tests := map[string]func() error{
		"create": func() error {
			_, err := host.createChild(ctx, "child", nil, nil, 1, "local/text", nil, "/", "/", nil, nil, nil, ParentIdentity{}, nil)
			return err
		},
		"state":  func() error { _, err := host.childState(ctx, "child"); return err },
		"answer": func() error { _, err := host.childAnswerRaw(ctx, "child"); return err },
		"prompt": func() error { return host.promptChild(ctx, "child", "test", nil) },
		"kill":   func() error { return host.killChild(ctx, "child", ChildCloseKilled) },
	}
	for name, call := range tests {
		t.Run(name, func(t *testing.T) {
			if err := call(); !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v, want context.Canceled", err)
			}
		})
	}
}
