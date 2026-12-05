package types

import "testing"

func TestCollectLaunchEnvFiltersOnlyInternalPrefix(t *testing.T) {
	got := CollectLaunchEnv(map[string]string{"PATH": "/usr/bin", "SSL_CERT_FILE": "/certs/ca.pem", "BEEHIVE_INTERNAL_WORKER": "1", "BEEHIVE_INTERNAL_": "bare"})
	want := map[string]string{"PATH": "/usr/bin", "SSL_CERT_FILE": "/certs/ca.pem"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for key, value := range want {
		if got[key] != value {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
