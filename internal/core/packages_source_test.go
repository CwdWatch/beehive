package core

import "testing"

func sourceKind(source string) string { return ParsePackageSource(source).Kind }

func TestParsePackageSourceForms(t *testing.T) {
	for _, test := range []struct{ source, kind string }{
		{"npm:@scope/pkg@1.2.3", "npm"}, {"npm:pkg", "npm"},
		{"git:github.com/user/repo@v1", "git"}, {"https://github.com/user/repo@v1", "git"},
		{"git:git@github.com:user/repo@v1", "git"}, {"ssh://git@github.com/user/repo@v1", "git"},
		{"/absolute/path/to/package", "local"}, {"./relative/path", "local"}, {"../relative/path", "local"},
		{"github.com/user/repo", "local"}, {"git://localhost/fixtures/repo.git", "local"},
	} {
		if got := sourceKind(test.source); got != test.kind {
			t.Errorf("%q kind=%q, want %q", test.source, got, test.kind)
		}
	}
}

func TestParseGitURLPreservesRepositoryRefAndHost(t *testing.T) {
	cases := []struct {
		source, repo, host, path, ref string
		pinned                        bool
	}{
		{"https://github.com/user/repo", "https://github.com/user/repo", "github.com", "user/repo", "", false},
		{"git:https://github.com/user/repo", "https://github.com/user/repo", "github.com", "user/repo", "", false},
		{"git:github.com/user/repo", "https://github.com/user/repo", "github.com", "user/repo", "", false},
		{"git:git@github.com:user/repo", "git@github.com:user/repo", "github.com", "user/repo", "", false},
		{"git:ssh://git@github.com/user/repo", "ssh://git@github.com/user/repo", "github.com", "user/repo", "", false},
		{"https://github.com/user/repo@v1.2.3", "https://github.com/user/repo", "github.com", "user/repo", "v1.2.3", true},
		{"https://github.com/user/repo@feature/branch", "https://github.com/user/repo", "github.com", "user/repo", "feature/branch", true},
		{"https://www.gitlab.com/user/repo.git", "https://www.gitlab.com/user/repo.git", "www.gitlab.com", "user/repo", "", false},
		{"https://github.com/user/repo#main", "https://github.com/user/repo#main", "github.com", "user/repo#main", "", false},
		{"https://codeberg.org/user/repo.git", "https://codeberg.org/user/repo.git", "codeberg.org", "user/repo", "", false},
		{"https://example.com/user/repo.git.git", "https://example.com/user/repo.git.git", "example.com", "user/repo", "", false},
	}
	for _, test := range cases {
		got := ParseGitURL(test.source)
		if got == nil {
			t.Errorf("%q was not parsed", test.source)
			continue
		}
		ref := ""
		if got.Ref != nil {
			ref = *got.Ref
		}
		if got.Repo != test.repo || got.Host != test.host || got.Path != test.path || ref != test.ref || got.Pinned != test.pinned {
			t.Errorf("%q -> %#v", test.source, got)
		}
	}
}

func TestLexicalResolveDropsExcessParentsForRelativeBase(t *testing.T) {
	for _, test := range []struct{ base, input, want string }{
		{"package", "../../target", "target"},
		{"", "target", "target"},
		{"package", "..", ""},
	} {
		if got := LexicalResolve(test.base, test.input); got != test.want {
			t.Errorf("LexicalResolve(%q, %q) = %q, want %q", test.base, test.input, got, test.want)
		}
	}
}

func TestParseNpmSpecAndLexicalPathHelpers(t *testing.T) {
	for _, test := range []struct{ spec, name, version string }{
		{"@scope/pkg@1.2.3", "@scope/pkg", "1.2.3"}, {"pkg", "pkg", ""}, {"@scope/pkg", "@scope/pkg", ""},
	} {
		name, version := ParseNpmSpec(test.spec)
		gotVersion := ""
		if version != nil {
			gotVersion = *version
		}
		if name != test.name || gotVersion != test.version {
			t.Errorf("ParseNpmSpec(%q)=(%q,%q)", test.spec, name, gotVersion)
		}
	}
	base := "/work/project"
	for _, test := range []struct{ input, want string }{{"sub/pkg", "/work/project/sub/pkg"}, {"../x", "/work/x"}, {"/abs", "/abs"}} {
		if got := LexicalResolve(base, test.input); got != test.want {
			t.Errorf("LexicalResolve(%q)=%q, want %q", test.input, got, test.want)
		}
	}
	if got := PathRelative(base, "/work"); got != ".." {
		t.Fatalf("PathRelative parent=%q", got)
	}
	if got := PathRelative(base, base); got != "" {
		t.Fatalf("PathRelative self=%q", got)
	}
}
