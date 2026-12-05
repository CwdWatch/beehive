package core

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

const (
	groupLabelsDirName      = "agents-view-groups"
	groupStoresDirName      = "groups"
	sessionArtifactsDirName = "session-artifacts"
)

type GroupLookup struct {
	AgentDir      string
	RootSessionID string
}
type SessionGroup struct {
	Name string
	Dir  string
}

func GroupLookupForArtifactDir(agentDir, artifactDir string) (GroupLookup, bool) {
	rel, err := filepath.Rel(filepath.Join(agentDir, sessionArtifactsDirName), artifactDir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return GroupLookup{}, false
	}
	root := strings.Split(rel, string(filepath.Separator))[0]
	if root == "" {
		return GroupLookup{}, false
	}
	return GroupLookup{AgentDir: agentDir, RootSessionID: root}, true
}

func (g GroupLookup) Resolve() (SessionGroup, bool) {
	raw, err := os.ReadFile(filepath.Join(g.AgentDir, groupLabelsDirName, g.RootSessionID))
	if err != nil {
		return SessionGroup{}, false
	}
	name := strings.TrimSpace(string(raw))
	if name == "" {
		return SessionGroup{}, false
	}
	return SessionGroup{Name: name, Dir: GetGroupHarnessStateDir(g.AgentDir, name)}, true
}

func GetGroupHarnessStateDir(agentDir, groupName string) string {
	var b strings.Builder
	for _, r := range groupName {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' {
			b.WriteRune(r)
		} else if !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
	}
	slug := strings.Trim(b.String(), "-")
	return filepath.Join(agentDir, "harness", groupStoresDirName, slug)
}
