package daemon

import (
	"strings"
	"testing"
)

func TestHoldRefusalQuotesResumeIdentityAndFlattensControls(t *testing.T) {
	id := "abc'\n--force"
	pid := uint32(42)
	out := refusalForFlavor(ThisBuild, HoldIdentity{PID: &pid, ActiveSessionID: &id}, "", "/usr/bin/beehive")
	if strings.Contains(out, "\n--force") || !strings.Contains(out, "'abc'\\'' --force'") {
		t.Fatalf("unsafe refusal: %s", out)
	}
}
