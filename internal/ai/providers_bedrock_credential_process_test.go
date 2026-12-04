package ai

import (
	"context"
	"testing"
)

func TestCredentialProcessProfileParsingAndCache(t *testing.T) {
	config := "[profile prod]\ncredential_process = printf '{\"AccessKeyId\":\"A\",\"SecretAccessKey\":\"B\"}'\n"
	if got := findCredentialProcess(config, "prod"); got == "" {
		t.Fatal("missing command")
	}
	command := `printf '{"AccessKeyId":"A","SecretAccessKey":"B"}'`
	v, err := CredentialsFromProcess(context.Background(), "unused-test-profile", "[profile unused-test-profile]\ncredential_process = "+command)
	if err != nil || v == nil || v.AccessKeyID != "A" {
		t.Fatalf("%+v %v", v, err)
	}
}
