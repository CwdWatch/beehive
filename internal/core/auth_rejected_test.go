package core

import (
	"reflect"
	"testing"
	"time"
)

func TestRejectedOAuthRecovery(t *testing.T) {
	for _, scenario := range []string{"refresh", "superseded", "runtime", "failure"} {
		t.Run(scenario, func(t *testing.T) {
			oauth := &testAuthOAuth{fail: scenario == "failure"}
			store := NewInMemoryAuthStorageWithoutEnv(AuthStorageData{}, oauth)
			old := AuthCredential{Type: "oauth", Access: "old-secret", Refresh: authStringPointer("old-refresh"), Expires: time.Now().Add(time.Hour).UnixMilli()}
			store.Set("provider", old)
			if scenario == "runtime" {
				store.SetRuntimeAPIKey("provider", "runtime")
			}
			newer := AuthCredential{Type: "oauth", Access: "peer", Expires: time.Now().Add(time.Hour).UnixMilli()}
			if scenario == "superseded" {
				peer := NewInMemoryAuthStorageWithoutEnv(AuthStorageData{}, nil)
				peer.backend = store.backend
				peer.Set("provider", newer)
			}
			err := store.RefreshRejectedOAuth("provider")
			if scenario == "failure" {
				failure, ok := err.(OAuthRefreshFailure)
				if !ok || failure.Reason != "invalid access [redacted]" {
					t.Fatalf("failure: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			wantCalls := 1
			if scenario == "superseded" || scenario == "runtime" {
				wantCalls = 0
			}
			if oauth.refreshes != wantCalls {
				t.Fatalf("refreshes = %d, want %d", oauth.refreshes, wantCalls)
			}
			got, ok := store.GetAll().Credential("provider")
			if !ok {
				t.Fatal("missing credential")
			}
			switch scenario {
			case "refresh":
				if got.Access != "new-access" {
					t.Fatalf("credential: %+v", got)
				}
			case "superseded":
				if !reflect.DeepEqual(got, newer) {
					t.Fatalf("credential: %+v, want %+v", got, newer)
				}
			case "runtime", "failure":
				if !reflect.DeepEqual(got, old) {
					t.Fatalf("credential: %+v, want %+v", got, old)
				}
			}
		})
	}
}
