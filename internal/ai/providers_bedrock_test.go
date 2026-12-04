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

func TestBedrockHTTPErrorParsing(t *testing.T) {
	got := bedrockHTTPError(403, `{"__type":"com.amazonaws#ThrottlingException","message":"slow"}`, nil)
	if got.Name != "ThrottlingException" || got.Message != "Throttling error: slow" {
		t.Fatalf("%+v", got)
	}
	fallback := bedrockHTTPError(500, "not-json", nil)
	if fallback.Name != "500" || fallback.Message != "500: UnknownError" {
		t.Fatalf("%+v", fallback)
	}
}
