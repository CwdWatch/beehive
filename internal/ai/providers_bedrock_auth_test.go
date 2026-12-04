package ai

import "testing"

func TestParseINICredentials(t *testing.T) {
	got := parseINICredentials("[other]\naws_access_key_id=no\n[profile prod]\naws_access_key_id = AKIA\naws_secret_access_key=secret\naws_session_token=token", "prod")
	if got == nil || got.AccessKeyID != "AKIA" || got.SecretAccessKey != "secret" || got.SessionToken == nil || *got.SessionToken != "token" {
		t.Fatalf("%+v", got)
	}
}

func TestAwsFilePathsOverridesNeedNoHome(t *testing.T) {
	p := awsFilePaths(func(k string) (string, bool) {
		if k == "AWS_CONFIG_FILE" {
			return "/config", true
		}
		return "", false
	}, "")
	if p.Config != "/config" || p.Credentials != "" {
		t.Fatalf("%+v", p)
	}
}

func TestBedrockCredentialResolutionPrefersEnv(t *testing.T) {
	values := map[string]string{"AWS_ACCESS_KEY_ID": "key", "AWS_SECRET_ACCESS_KEY": "secret", "AWS_SESSION_TOKEN": "session"}
	got, err := ResolveBedrockCredentials("", func(k string) (string, bool) { v, ok := values[k]; return v, ok }, "")
	if err != nil || got == nil || got.AccessKeyID != "key" || got.SessionToken == nil || *got.SessionToken != "session" {
		t.Fatalf("%+v %v", got, err)
	}
}
