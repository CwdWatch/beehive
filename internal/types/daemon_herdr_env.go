package types

var herdrClientEnvKeys = [...]string{"HERDR_ENV", "HERDR_PANE_ID", "HERDR_SOCKET_PATH", "HERDR_TAB_ID", "HERDR_WORKSPACE_ID", "HERDR_PI_IDLE_DEBOUNCE_MS", "HERDR_PI_RETRY_GRACE_MS"}

func FilterClientEnv(env map[string]string) map[string]string {
	allow := make(map[string]struct{}, len(herdrClientEnvKeys))
	for _, key := range herdrClientEnvKeys {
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
