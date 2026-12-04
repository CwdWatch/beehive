package core

import (
	"strings"
	"testing"
	"time"
)

func TestRunCommandCaptureTrimsAndTimesOut(t *testing.T) {
	out, err := RunCommandCapture("printf", []string{" hi "}, "", 0, nil)
	if err != nil || out != "hi" {
		t.Fatalf("capture=%q err=%v", out, err)
	}
	_, err = RunCommandCapture("sleep", []string{"2"}, "", 10*time.Millisecond, nil)
	if err == nil || !strings.Contains(err.Error(), "timed out after 10ms") {
		t.Fatalf("timeout: %v", err)
	}
}
