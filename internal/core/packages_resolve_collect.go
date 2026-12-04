package core

import (
	"os"
	"path/filepath"
)

// collectPackageResourcePaths expands manifest entries or convention directories.
func collectPackageResourcePaths(root string, typ ResourceType) []string {
	manifest := readBeehiveManifest(root)
	if manifest == nil || manifest.entries(typ) == nil {
		return collectResourceFiles(filepath.Join(root, resourceTypeDirName(typ)), typ)
	}
	out := []string{}
	for _, entry := range *manifest.entries(typ) {
		pattern := filepath.Join(root, filepath.FromSlash(entry))
		matches, _ := filepath.Glob(pattern)
		if len(matches) == 0 {
			if _, e := os.Stat(pattern); e == nil {
				matches = []string{pattern}
			}
		}
		for _, p := range matches {
			if st, e := os.Stat(p); e == nil && !st.IsDir() {
				out = append(out, p)
			}
		}
	}
	return out
}
