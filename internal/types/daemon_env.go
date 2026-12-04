package types

var HerdrClientEnvKeys = []string{"HERDR_ENV", "HERDR_PANE_ID", "HERDR_SOCKET_PATH", "HERDR_TAB_ID", "HERDR_WORKSPACE_ID", "HERDR_PI_IDLE_DEBOUNCE_MS", "HERDR_PI_RETRY_GRACE_MS"}

func CollectClientEnv(source func(string) (string, bool)) map[string]string {
	m := map[string]string{}
	for _, k := range HerdrClientEnvKeys {
		if v, ok := source(k); ok && v != "" {
			m[k] = v
		}
	}
	return m
}
func FilterClientEnv(env map[string]string) map[string]string {
	allow := map[string]bool{}
	for _, k := range HerdrClientEnvKeys {
		allow[k] = true
	}
	m := map[string]string{}
	for k, v := range env {
		if allow[k] && v != "" {
			m[k] = v
		}
	}
	return m
}
