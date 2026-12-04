package core

import (
	"reflect"
	"testing"
)

func TestBuildResourceGroupsUsesOriginScopeAndDisplayOrdering(t *testing.T) {
	resolved := ResolvedPaths{
		Skills: []ResolvedResource{
			{Path: "/agent/skills/z/SKILL.md", Metadata: PathMetadata{Source: AutoResourceSource, Scope: ScopeUser, Origin: TopLevelOrigin}},
			{Path: "/work/.beehive/skills/proj/SKILL.md", Metadata: PathMetadata{Source: LocalResourceSource, Scope: ScopeProject, Origin: TopLevelOrigin}},
			{Path: "/pkg/skills/a/SKILL.md", Metadata: PathMetadata{Source: PackageResourceSource("npm:pkg"), Scope: ScopeUser, Origin: PackageOrigin}},
		},
	}
	groups := BuildResourceGroups(resolved)
	labels := []string{}
	for _, g := range groups {
		labels = append(labels, g.Label)
	}
	want := []string{"npm:pkg (user)", "User (~/.beehive/)", "Project settings"}
	if !reflect.DeepEqual(labels, want) {
		t.Fatalf("labels=%v want %v", labels, want)
	}
	if groups[0].Subgroups[0].Items[0].DisplayName != "a" {
		t.Fatalf("skill folder display name: %+v", groups[0].Subgroups[0].Items[0])
	}
}
