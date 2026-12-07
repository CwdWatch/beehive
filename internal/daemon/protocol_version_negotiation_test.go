package daemon

import (
	"fmt"
	"testing"
)

func TestSupervisorProtocolNegotiation(t *testing.T) {
	cases := []struct {
		protocol string
		accepted bool
	}{
		{`{"name":"beehive.daemon","version":7}`, true},
		{`{"name":"beehive.daemon","version":6}`, false},
		{`{"name":"beehive.daemon","version":8}`, false},
		{`{"Name":"beehive.daemon","Version":7}`, false},
		{`{"name":"beehive.daemon","version":7,"Version":8}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.protocol, func(t *testing.T) {
			line := fmt.Sprintf(`{"type":"command","id":"1","protocol":%s,"command":{"type":"list"}}`, tc.protocol)
			_, err := ParseSupervisorCommandLine(line)
			if (err == nil) != tc.accepted {
				t.Fatalf("accepted=%t, err=%v", tc.accepted, err)
			}
		})
	}
}
