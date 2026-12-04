package daemon

import "path/filepath"

// FamilyDescendsFrom walks parent links from start to any root, stopping safely on cycles.
func FamilyDescendsFrom(parentByChild map[string]string, start string, roots map[string]struct{}) bool {
	visited := make(map[string]struct{})
	current := filepath.Clean(start)
	for {
		if _, seen := visited[current]; seen {
			return false
		}
		visited[current] = struct{}{}
		if _, root := roots[current]; root {
			return true
		}
		parent, ok := parentByChild[current]
		if !ok {
			return false
		}
		current = filepath.Clean(parent)
	}
}
