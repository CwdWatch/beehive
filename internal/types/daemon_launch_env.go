package types

import (
	"os"
	"strings"
	"unicode/utf8"
)

const InternalEnvPrefix = "BEEHIVE_INTERNAL_"

func CollectLaunchEnv(source map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range source {
		if !strings.HasPrefix(k, InternalEnvPrefix) {
			out[k] = v
		}
	}
	return out
}

// CollectProcessLaunchEnv copies the current process environment while omitting
// entries that cannot be represented as UTF-8 JSON strings.
func CollectProcessLaunchEnv() map[string]string {
	source := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok && utf8.ValidString(key) && utf8.ValidString(value) {
			source[key] = value
		}
	}
	return CollectLaunchEnv(source)
}
