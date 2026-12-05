package core

import "testing"

func TestLiteralPrivateHostClassification(t *testing.T) {
	for _, host := range []string{"localhost", "LocalHost", "app.localhost", "127.0.0.1", "10.0.0.1", "0.0.0.0", "172.16.1.2", "192.168.1.1", "169.254.1.1", "[::]", "[::1]", "[fe80::1]", "[fc00::1]", "[fd12::1]", "[::ffff:127.0.0.1]", "999.1.1.1", "[zz::1]"} {
		if !IsLiteralPrivateOrLoopbackHost(host) {
			t.Errorf("%s should be refused", host)
		}
	}
	for _, host := range []string{"mcp.linear.app", "8.8.8.8", "01.2.3.4", "1..2.3", "172.32.0.1", "172.32.1.2", "[2606:4700::6810:85e5]", "[2001:db8::1]", "[ff02::1]", "[::ffff:808:808]"} {
		if IsLiteralPrivateOrLoopbackHost(host) {
			t.Errorf("%s should pass", host)
		}
	}
}
