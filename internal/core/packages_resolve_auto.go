package core

import (
	"os"
	"path/filepath"
)

// addAutoDiscoveredPackageResources adds scope convention directories when they exist.
func (m *PackageManager) addAutoDiscoveredPackageResources(a *ResourceAccumulator) {
	for _, scope := range []UserOrProject{Project, User} {
		base := m.baseDir(scope)
		meta := PathMetadata{Source: AutoResourceSource, Scope: SourceScope(scope), Origin: TopLevelOrigin, BaseDir: base}
		for _, typ := range []ResourceType{SkillsResource, PromptsResource} {
			dir := filepath.Join(base, resourceTypeDirName(typ))
			if _, e := os.Stat(dir); e != nil {
				continue
			}
			for _, f := range collectResourceFiles(dir, typ) {
				a.mapFor(typ).Add(f, meta, nil)
			}
		}
	}
}
