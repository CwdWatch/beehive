package core

import (
	"path/filepath"
	"strings"
)

type UserOrProject string

const (
	User    UserOrProject = "user"
	Project UserOrProject = "project"
)

func (s UserOrProject) AsString() string { return string(s) }

type GitSource struct {
	Repo, Host, Path string
	Ref              *string
	Pinned           bool
}
type LocalSource struct{ Path string }
type ParsedSource struct {
	Kind  string
	Npm   *NpmSource
	Git   *GitSource
	Local *LocalSource
}

func splitPackageRef(url string) (string, *string) {
	var path string
	if rest, ok := strings.CutPrefix(url, "git@"); ok {
		_, p, found := strings.Cut(rest, ":")
		if found {
			path = p
		}
	}
	if path == "" {
		if i := strings.Index(url, "://"); i >= 0 {
			j := strings.Index(url[i+3:], "/")
			if j >= 0 {
				path = url[i+4+j:]
			}
		}
	}
	if path == "" {
		if i := strings.Index(url, "/"); i >= 0 {
			path = url[i+1:]
		}
	}
	i := strings.Index(path, "@")
	if i <= 0 || i == len(path)-1 {
		return url, nil
	}
	ref := path[i+1:]
	repo := url
	if strings.HasPrefix(url, "git@") {
		repo = url[:strings.Index(url, ":")+1] + path[:i]
	} else if x := strings.Index(url, "://"); x >= 0 {
		start := strings.Index(url[x+3:], "/") + x + 3
		repo = url[:start] + path[:i]
	} else {
		repo = url[:strings.Index(url, "/")+1] + path[:i]
	}
	return repo, &ref
}
func isProtocolPackageURL(s string) bool {
	s = strings.ToLower(s)
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "ssh://") || strings.HasPrefix(s, "git://")
}
func ParseGitURL(source string) *GitSource {
	s := strings.TrimSpace(source)
	pref := strings.HasPrefix(s, "git:")
	if pref {
		s = strings.TrimSpace(strings.TrimPrefix(s, "git:"))
	} else if !isProtocolPackageURL(s) {
		return nil
	}
	repo, ref := splitPackageRef(s)
	var host, path string
	if strings.HasPrefix(repo, "git@") {
		rest := strings.TrimPrefix(repo, "git@")
		host, path, _ = strings.Cut(rest, ":")
	} else if isProtocolPackageURL(repo) {
		i := strings.Index(repo, "://")
		rest := repo[i+3:]
		j := strings.Index(rest, "/")
		if j < 0 {
			return nil
		}
		authority := rest[:j]
		if k := strings.LastIndex(authority, "@"); k >= 0 {
			authority = authority[k+1:]
		}
		host = authority
		if k := strings.Index(host, ":"); k >= 0 {
			host = host[:k]
		}
		path = rest[j+1:]
	} else {
		host, path, _ = strings.Cut(repo, "/")
		if !strings.Contains(host, ".") && host != "localhost" {
			return nil
		}
		repo = "https://" + repo
	}
	path = strings.TrimSuffix(strings.TrimPrefix(path, "/"), ".git")
	if host == "" || path == "" || len(strings.Split(path, "/")) < 2 {
		return nil
	}
	known := map[string]string{"www.github.com": "github.com", "git.github.com": "github.com", "github.com": "github.com", "gist.github.com": "gist.github.com", "www.gitlab.com": "gitlab.com", "gitlab.com": "gitlab.com", "www.bitbucket.org": "bitbucket.org", "bitbucket.org": "bitbucket.org"}
	if canonical, ok := known[host]; ok {
		host = canonical
	}
	return &GitSource{Repo: repo, Host: host, Path: path, Ref: ref, Pinned: ref != nil}
}
func IsLocalPath(value string) bool {
	s := strings.TrimSpace(value)
	for _, p := range []string{"npm:", "git:", "github:", "http:", "https:", "ssh:"} {
		if strings.HasPrefix(s, p) {
			return false
		}
	}
	return true
}
func ParseNpmSpec(spec string) (string, *string) {
	i := strings.Index(spec[min(1, len(spec)):], "@")
	if i < 0 {
		return spec, nil
	}
	i++
	if i == 0 || i >= len(spec)-1 {
		return spec, nil
	}
	v := spec[i+1:]
	return spec[:i], &v
}
func ParsePackageSource(source string) ParsedSource {
	if s, ok := strings.CutPrefix(source, "npm:"); ok {
		s = strings.TrimSpace(s)
		n, v := ParseNpmSpec(s)
		return ParsedSource{Kind: "npm", Npm: &NpmSource{Spec: s, Name: n, Pinned: v != nil}}
	}
	if IsLocalPath(source) {
		return ParsedSource{Kind: "local", Local: &LocalSource{Path: source}}
	}
	if g := ParseGitURL(source); g != nil {
		return ParsedSource{Kind: "git", Git: g}
	}
	return ParsedSource{Kind: "local", Local: &LocalSource{Path: source}}
}
func LexicalResolve(base, input string) string {
	if !filepath.IsAbs(input) {
		input = filepath.Join(base, input)
	}
	return filepath.Clean(input)
}
func PathRelative(from, to string) string {
	a, e := filepath.Rel(from, to)
	if e != nil {
		return to
	}
	return filepath.ToSlash(a)
}
