package core

import "os"

const PluginProvider = "plugin"

// PluginPython selects the configured plugin or kernel Python interpreter.
func PluginPython(kernelPython string) string {
	for _, key := range []string{"BEEHIVE_PLUGIN_PYTHON", "BEEHIVE_KERNEL_PYTHON"} {
		if p := os.Getenv(key); p != "" {
			return p
		}
	}
	return kernelPython
}
