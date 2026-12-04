package core

import (
	"net"
	"strings"
)

// IsLiteralPrivateOrLoopbackHost performs a structural literal-address check only.
func IsLiteralPrivateOrLoopbackHost(hostname string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(hostname, "["), "]"))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		if strings.Count(h, ".") == 3 {
			for _, p := range strings.Split(h, ".") {
				if p == "" {
					continue
				}
				for _, c := range p {
					if c < '0' || c > '9' {
						return false
					}
				}
			}
			return true
		}
		if strings.Contains(h, ":") {
			return true
		}
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		return v4[0] == 127 || v4[0] == 10 || v4[0] == 0 || (v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31) || (v4[0] == 192 && v4[1] == 168) || (v4[0] == 169 && v4[1] == 254)
	}
	return ip.IsUnspecified() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || (ip[0]&0xfe) == 0xfc
}
