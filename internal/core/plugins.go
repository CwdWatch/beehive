package core

import "os"

const PluginProvider = "plugin"

// PluginPython selects the configured plugin interpreter, then the kernel
// interpreter, then the Python in Beehive's kernel virtual environment.
func PluginPython() string {
	for _, key := range []string{"BEEHIVE_PLUGIN_PYTHON", "BEEHIVE_KERNEL_PYTHON"} {
		if python := os.Getenv(key); python != "" {
			return python
		}
	}
	return KernelVenvPython(KernelVenvDir())
}
