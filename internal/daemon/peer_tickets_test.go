package daemon

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMintPeerGrantUsesUUIDIdentifiersAndTenSecondExpiry(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	first := MintPeerGrant("worker", "session", PeerGrantSessionClient, now, "generation")
	second := MintPeerGrant("worker", "session", PeerGrantSessionClient, now, "generation")

	grantID, err := uuid.Parse(first.GrantID)
	if err != nil || grantID.Version() != 4 {
		t.Fatalf("grant id = %q, want UUID v4 (err %v)", first.GrantID, err)
	}
	token, err := uuid.Parse(first.Token)
	if err != nil || token.Version() != 4 || len(first.Token) != 32 {
		t.Fatalf("token = %q, want compact UUID v4 (err %v)", first.Token, err)
	}
	if first.GrantID == second.GrantID || first.Token == second.Token {
		t.Fatal("minted grants must have unique ids and tokens")
	}
	expires, err := time.Parse(time.RFC3339Nano, first.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	if !expires.Equal(now.Add(10 * time.Second)) {
		t.Fatalf("grant expiry = %s, want %s", expires, now.Add(10*time.Second))
	}
	if first.Purpose != string(PeerGrantSessionClient) || first.WorkerInstanceID != "worker" || first.ActiveSessionID != "session" {
		t.Fatalf("minted grant binding = %#v", first)
	}
}

func TestEffectiveWorkerState(t *testing.T) {
	cases := []struct {
		name      string
		connected bool
		lifecycle string
		stopping  bool
		want      string
	}{
		{name: "stopping takes precedence", connected: true, lifecycle: "ready", stopping: true, want: "stopping"},
		{name: "failed lifecycle", connected: true, lifecycle: "failed", want: "failed"},
		{name: "disconnected ready worker", lifecycle: "ready", want: "recovering"},
		{name: "connected ready worker", connected: true, lifecycle: "ready", want: "ready"},
		{name: "starting worker", lifecycle: "starting", want: "starting"},
		{name: "recovering worker", lifecycle: "recovering", want: "recovering"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := EffectiveWorkerState(test.connected, test.lifecycle, test.stopping); got != test.want {
				t.Fatalf("EffectiveWorkerState() = %q, want %q", got, test.want)
			}
		})
	}
}
