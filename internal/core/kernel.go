package core

// PythonProcessEnvironment returns the sanitized environment used before Python
// initializes so ambient import roots and the user site cannot affect the kernel.
func PythonProcessEnvironment() map[string]string { return InheritedPythonEnv() }
