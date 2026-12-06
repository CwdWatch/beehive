package core

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

const uvInstallCommand = "curl -LsSf https://astral.sh/uv/install.sh | sh"

func EnsureUV(project *string) (UvCommand, error) {
	name := "uv"
	if runtime.GOOS == "windows" {
		name = "uv.exe"
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		path := filepath.Join(dir, name)
		if !SafeExecutablePath(path, project) {
			continue
		}
		if st, e := os.Stat(path); e == nil && st.Mode().IsRegular() && (runtime.GOOS == "windows" || st.Mode().Perm()&0111 != 0) {
			return UvCommand{Executable: path, Project: project}, nil
		}
	}
	path := filepath.Join(userHomeDir(), ".local", "bin", name)
	if SafeExecutablePath(path, project) || safeHomeUV(path, project) {
		if st, e := os.Stat(path); e == nil && st.Mode().IsRegular() && (runtime.GOOS == "windows" || st.Mode().Perm()&0111 != 0) {
			return UvCommand{Executable: path, Project: project}, nil
		}
	}
	return UvCommand{}, fmt.Errorf("uv is required to set up the Python kernel. Install uv yourself: %s", uvInstallCommand)
}
