package ai

import "testing"

func TestParseINICredentials(t *testing.T) {
	got := parseINICredentials("[other]\naws_access_key_id=no\n[profile prod]\naws_access_key_id = AKIA\naws_secret_access_key=secret\naws_session_token=token", "prod")
	if got == nil || got.AccessKeyID != "AKIA" || got.SecretAccessKey != "secret" || got.SessionToken == nil || *got.SessionToken != "token" {
		t.Fatalf("%+v", got)
	}
}
