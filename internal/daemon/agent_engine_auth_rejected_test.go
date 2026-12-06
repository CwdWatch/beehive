package daemon

import (
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

type rejectedTestOAuth struct{ refreshes int }

func (*rejectedTestOAuth) APIKeyFor(_ string, c core.AuthCredential) *string { return &c.Access }
func (o *rejectedTestOAuth) Refresh(_ string, _ core.AuthStorageData) (core.AuthCredential, error) {
	o.refreshes++
	return core.AuthCredential{Type: "oauth", Access: "new", Expires: time.Now().Add(time.Hour).UnixMilli()}, nil
}

func TestRefreshRejectedRequestAuth(t *testing.T) {
	for _, runtime := range []bool{false, true} {
		oauth := &rejectedTestOAuth{}
		store := core.NewInMemoryAuthStorageWithoutEnv(core.AuthStorageData{}, oauth)
		store.Set("provider", core.AuthCredential{Type: "oauth", Access: "old", Expires: time.Now().Add(time.Hour).UnixMilli()})
		if runtime {
			store.SetRuntimeAPIKey("provider", "runtime")
		}
		engine := &AgentSessionEngine{requestAuth: store}
		if err := engine.RefreshRejectedRequestAuth("provider"); err != nil {
			t.Fatal(err)
		}
		want := 1
		if runtime {
			want = 0
		}
		if oauth.refreshes != want {
			t.Fatalf("runtime=%v: refreshes=%d, want %d", runtime, oauth.refreshes, want)
		}
	}
}
