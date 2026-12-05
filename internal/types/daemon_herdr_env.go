package types

var HerdrClientEnvKeys = []string{"HERDR_ENV", "HERDR_PANE_ID", "HERDR_SOCKET_PATH", "HERDR_TAB_ID", "HERDR_WORKSPACE_ID", "HERDR_PI_IDLE_DEBOUNCE_MS", "HERDR_PI_RETRY_GRACE_MS"}

func CollectClientEnv(source func(string) (string, bool)) map[string]string {
	m := map[string]string{}
	for _, key := range HerdrClientEnvKeys {
		if value, ok := source(key); ok && value != "" {
			m[key] = value
		}
	}
	return m
}
func FilterClientEnv(env map[string]string) map[string]string {
	allow := make(map[string]struct{}, len(HerdrClientEnvKeys))
	for _, key := range HerdrClientEnvKeys {
		allow[key] = struct{}{}
	}
	m := map[string]string{}
	for key, value := range env {
		if _, ok := allow[key]; ok && value != "" {
			m[key] = value
		}
	}
	return m
}
