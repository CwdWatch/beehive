package types

import (
	"encoding/json"
	"testing"
)

func TestRemoteCompactionForMatchesProviderAndModel(t *testing.T) {
	message := UserMessage{Rest: NewOrderedObject()}
	message.Rest.Set(RemoteCompactionKey, json.RawMessage(`{"remote":{"provider":"openai","model":"m","payload":{"opaque":1}},"extraText":"digest"}`))
	if got := message.RemoteCompactionFor("openai", "other"); got != nil {
		t.Fatalf("mismatched model returned replay: %+v", got)
	}
	got := message.RemoteCompactionFor("openai", "m")
	if got == nil || got.ExtraText == nil || *got.ExtraText != "digest" {
		t.Fatalf("matching replay=%+v", got)
	}
}
