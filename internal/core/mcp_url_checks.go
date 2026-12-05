package core

import (
	"strconv"
	"strings"
)

// IsLiteralPrivateOrLoopbackHost performs the structural literal-address check used by catalog validation.
func IsLiteralPrivateOrLoopbackHost(hostname string) bool {
	host := strings.ToLower(strings.TrimRight(strings.TrimLeft(hostname, "["), "]"))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if address, status := parseLiteralIPv4(host); status != 0 {
		return status == 2 || privateIPv4(address)
	}
	if !strings.Contains(host, ":") {
		return false
	}
	words, ok := expandLiteralIPv6(host)
	if !ok {
		return true
	}
	if words == [8]uint16{} || words == [8]uint16{0, 0, 0, 0, 0, 0, 0, 1} {
		return true
	}
	if words[0] == 0 && words[1] == 0 && words[2] == 0 && words[3] == 0 && words[4] == 0 && words[5] == 0xffff {
		return privateIPv4([4]byte{byte(words[6] >> 8), byte(words[6]), byte(words[7] >> 8), byte(words[7])})
	}
	return words[0]&0xffc0 == 0xfe80 || words[0]&0xfe00 == 0xfc00
}

// parseLiteralIPv4 returns status 0 for a non-quad, 1 for a parsed quad, and 2 for a refused quad.
func parseLiteralIPv4(host string) ([4]byte, int) {
	parts := strings.Split(host, ".")
	if len(parts) != 4 {
		return [4]byte{}, 0
	}
	var address [4]byte
	for index, part := range parts {
		if strings.HasPrefix(part, "+") {
			part = part[1:]
		}
		value, err := strconv.ParseUint(part, 10, 32)
		if err != nil {
			return [4]byte{}, 0
		}
		if value > 255 {
			return [4]byte{}, 2
		}
		address[index] = byte(value)
	}
	return address, 1
}

func privateIPv4(address [4]byte) bool {
	a, b := address[0], address[1]
	return a == 127 || a == 10 || a == 0 || (a == 172 && b >= 16 && b <= 31) || (a == 192 && b == 168) || (a == 169 && b == 254)
}

func expandLiteralIPv6(address string) ([8]uint16, bool) {
	var words [8]uint16
	separator := strings.Index(address, "::")
	var head, tail string
	hasCompression := separator >= 0
	if hasCompression {
		head, tail = address[:separator], address[separator+2:]
	} else {
		head = address
	}
	headParts := []string{}
	if head != "" {
		headParts = strings.Split(head, ":")
	}
	tailParts := []string{}
	if hasCompression && tail != "" {
		tailParts = strings.Split(tail, ":")
	}
	total := len(headParts) + len(tailParts)
	fill := 0
	if hasCompression {
		if total > 7 {
			return words, false
		}
		fill = 8 - total
	} else {
		if total != 8 {
			return words, false
		}
		for _, part := range headParts {
			if part == "" {
				return words, false
			}
		}
	}
	parse := func(part string) (uint16, bool) {
		if part == "" {
			return 0, true
		}
		value, err := strconv.ParseUint(part, 16, 16)
		return uint16(value), err == nil
	}
	for index, part := range headParts {
		word, ok := parse(part)
		if !ok {
			return words, false
		}
		words[index] = word
	}
	for index, part := range tailParts {
		word, ok := parse(part)
		if !ok {
			return words, false
		}
		words[len(headParts)+fill+index] = word
	}
	return words, true
}
