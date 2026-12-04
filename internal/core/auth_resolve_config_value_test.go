package core

import (
	"os"
	"testing"
)

func TestResolveEnvOrLiteralSemantics(t *testing.T) {
	const key = "BEEHIVE_TEST_AUTH_VALUE_UNSET"
	os.Unsetenv(key)
	if got := resolveEnvOrLiteral(key); got == nil || *got != key {
		t.Fatalf("unset env fallback=%v", got)
	}
	t.Setenv(key, "")
	if got := resolveEnvOrLiteral(key); got != nil {
		t.Fatalf("empty env value=%v", *got)
	}
	t.Setenv(key, "secret")
	if got := resolveEnvOrLiteral(key); got == nil || *got != "secret" {
		t.Fatalf("set env value=%v", got)
	}
}
