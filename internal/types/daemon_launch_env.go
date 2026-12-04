package types

import "strings"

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
