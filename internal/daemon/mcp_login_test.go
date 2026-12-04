package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerMcpLoginUiRecordsAuthAndRefusesPrompt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth-url.txt")
	ui := &WorkerMcpLoginUi{authURLFile: path}
	ui.OnAuth("https://example.test/authorize", "Sign in")
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "https://example.test/authorize" {
		t.Fatalf("url=%q err=%v", got, err)
	}
	if _, err = ui.OnPrompt(context.Background(), "code", "Paste code"); err == nil || err.Error() != "Login cancelled" {
		t.Fatalf("prompt error=%v", err)
	}
	if ui.OnManualCodeInput() {
		t.Fatal("worker must not expose manual code input")
	}
}
