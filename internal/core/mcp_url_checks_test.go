package core

import "testing"

func TestLiteralPrivateHostClassification(t *testing.T) {
	for _, host := range []string{"localhost", "app.localhost", "127.0.0.1", "10.0.0.1", "192.168.1.1", "[::1]", "[fc00::1]", "999.1.1.1", "[zz::1]"} {
		if !IsLiteralPrivateOrLoopbackHost(host) {
			t.Errorf("%s should be refused", host)
		}
	}
	for _, host := range []string{"mcp.linear.app", "8.8.8.8", "172.32.1.2", "[2606:4700::6810:85e5]"} {
		if IsLiteralPrivateOrLoopbackHost(host) {
			t.Errorf("%s should pass", host)
		}
	}
}
