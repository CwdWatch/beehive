package ai

import "strconv"

func ShortHash(input string) string {
	var h1 uint32 = 0xdeadbeef
	var h2 uint32 = 0x41c6ce57
	for _, r := range input {
		u := uint32(r)
		if u > 0xffff {
			u -= 0x10000
			a := uint32(0xd800) + (u >> 10)
			b := uint32(0xdc00) + (u & 0x3ff)
			h1 = (h1 ^ a) * 2654435761
			h2 = (h2 ^ a) * 1597334677
			u = b
		}
		h1 = (h1 ^ u) * 2654435761
		h2 = (h2 ^ u) * 1597334677
	}
	h1 = ((h1 ^ (h1 >> 16)) * 2246822507) ^ ((h2 ^ (h2 >> 13)) * 3266489909)
	h2 = ((h2 ^ (h2 >> 16)) * 2246822507) ^ ((h1 ^ (h1 >> 13)) * 3266489909)
	return strconv.FormatUint(uint64(h2), 36) + strconv.FormatUint(uint64(h1), 36)
}
