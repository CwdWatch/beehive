package daemon

// WorkerLaunchEnvironment overlays client launch values and then internal identity
// values over the inherited daemon environment. RLM_DEPTH is always removed so a
// worker launched from an agent shell starts at depth zero.
func WorkerLaunchEnvironment(inherited, clientLaunch, internal map[string]string) map[string]string {
	env := make(map[string]string, len(inherited)+len(clientLaunch)+len(internal))
	for key, value := range inherited {
		env[key] = value
	}
	for key, value := range clientLaunch {
		env[key] = value
	}
	for key, value := range internal {
		env[key] = value
	}
	delete(env, "RLM_DEPTH")
	return env
}
