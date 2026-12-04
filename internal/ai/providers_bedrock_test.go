package ai

import "testing"

func TestBedrockExceptionMessages(t *testing.T) {
	if got := bedrockExceptionMessage("ThrottlingException", "slow"); got != "Throttling error: slow" {
		t.Fatal(got)
	}
	if got := bedrockExceptionMessage("Other", "bad"); got != "Other: bad" {
		t.Fatal(got)
	}
}
