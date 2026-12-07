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

func splitRefAfter(path string) (string, string, bool) {
	index := strings.IndexByte(path, '@')
	if index <= 0 || index == len(path)-1 {
		return "", "", false
	}
	return path[:index], path[index+1:], true
}

func splitProtocolURL(url string) (string, string, bool) {
	schemeEnd := strings.Index(url, "://")
	if schemeEnd < 0 {
		return "", "", false
	}
	offset := strings.Index(url[schemeEnd+3:], "/")
	if offset < 0 {
		return "", "", false
	}
	pathStart := schemeEnd + 3 + offset
	return url[:pathStart], url[pathStart:], true
}

func splitRef(url string) (string, *string) {
	if rest, ok := strings.CutPrefix(url, "git@"); ok {
		if host, path, found := strings.Cut(rest, ":"); found {
			if repo, ref, ok := splitRefAfter(path); ok {
				value := ref
				return "git@" + host + ":" + repo, &value
			}
			return url, nil
		}
	}
	if prefix, path, ok := splitProtocolURL(url); ok {
		if repo, ref, found := splitRefAfter(strings.TrimLeft(path, "/")); found {
			value := ref
			return prefix + "/" + repo, &value
		}
		return url, nil
	}
	if host, path, found := strings.Cut(url, "/"); found {
		if repo, ref, ok := splitRefAfter(path); ok {
			value := ref
			return host + "/" + repo, &value
		}
	}
	return url, nil
}

type hostedInfo struct {
	domain, user, project string
	committish            *string
}

var hostedShortcuts = map[string]string{"github:": "github.com", "gitlab:": "gitlab.com", "bitbucket:": "bitbucket.org", "gist:": "gist.github.com"}
var hostedDomains = map[string]string{"github.com": "github.com", "www.github.com": "github.com", "git.github.com": "github.com", "gist.github.com": "gist.github.com", "gitlab.com": "gitlab.com", "www.gitlab.com": "gitlab.com", "bitbucket.org": "bitbucket.org", "www.bitbucket.org": "bitbucket.org"}

func trimGitSuffixes(value string) string {
	for strings.HasSuffix(value, ".git") {
		value = strings.TrimSuffix(value, ".git")
	}
	return value
}

func hostedFromURL(candidate string) *hostedInfo {
	urlPart := candidate
	var committish *string
	if before, after, ok := strings.Cut(candidate, "#"); ok {
		urlPart = before
		committish = &after
	}
	for prefix, domain := range hostedShortcuts {
		if rest, ok := strings.CutPrefix(urlPart, prefix); ok {
			user, project, found := strings.Cut(rest, "/")
			if !found || user == "" || project == "" {
				return nil
			}
			return &hostedInfo{domain: domain, user: user, project: trimGitSuffixes(project), committish: committish}
		}
	}
	url := strings.TrimPrefix(urlPart, "git+")
	prefix, path, ok := splitProtocolURL(url)
	if !ok {
		return nil
	}
	authority := prefix[strings.Index(prefix, "://")+3:]
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		authority = authority[at+1:]
	}
	host, _, _ := strings.Cut(authority, ":")
	domain, known := hostedDomains[host]
	if !known {
		return nil
	}
	// Rust splits the leading slash too, so protocol URLs fall back to generic parsing.
	user, project, found := strings.Cut(path, "/")
	if !found || user == "" || project == "" {
		return nil
	}
	return &hostedInfo{domain: domain, user: user, project: trimGitSuffixes(project), committish: committish}
}

func isProtocolURL(url string) bool {
	lower := strings.ToLower(url)
	return strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "ssh://") || strings.HasPrefix(lower, "git://")
}

func parseGenericGitURL(url string) *GitSource {
	repo, ref := splitRef(url)
	var host, path, cloneURL string
	switch {
	case strings.HasPrefix(repo, "git@"):
		rest := strings.TrimPrefix(repo, "git@")
		var found bool
		host, path, found = strings.Cut(rest, ":")
		if !found {
			return nil
		}
		cloneURL = repo
	case isProtocolURL(repo):
		prefix, urlPath, ok := splitProtocolURL(repo)
		if !ok {
			return nil
		}
		authority := prefix[strings.Index(prefix, "://")+3:]
		if at := strings.LastIndexByte(authority, '@'); at >= 0 {
			authority = authority[at+1:]
		}
		host, _, _ = strings.Cut(authority, ":")
		path = strings.TrimLeft(urlPath, "/")
		cloneURL = repo
	default:
		var found bool
		host, path, found = strings.Cut(repo, "/")
		if !found || (!strings.Contains(host, ".") && host != "localhost") {
			return nil
		}
		cloneURL = "https://" + repo
	}
	path = strings.TrimLeft(trimGitSuffixes(path), "/")
	if host == "" || path == "" || len(strings.Split(path, "/")) < 2 {
		return nil
	}
	return &GitSource{Repo: cloneURL, Host: host, Path: path, Ref: ref, Pinned: ref != nil}
}

func ParseGitURL(source string) *GitSource {
	trimmed := strings.TrimSpace(source)
	hasGitPrefix := strings.HasPrefix(trimmed, "git:")
	url := trimmed
	if hasGitPrefix {
		url = strings.TrimSpace(strings.TrimPrefix(trimmed, "git:"))
	} else if !isProtocolURL(url) {
		return nil
	}
	splitRepo, ref := splitRef(url)
	candidates := make([]string, 0, 2)
	if ref != nil {
		candidates = append(candidates, splitRepo+"#"+*ref)
	}
	candidates = append(candidates, url)
	for _, candidate := range candidates {
		info := hostedFromURL(candidate)
		if info == nil {
			continue
		}
		if ref != nil && strings.Contains(info.project, "@") {
			continue
		}
		httpsPrefixed := !strings.HasPrefix(splitRepo, "http://") && !strings.HasPrefix(splitRepo, "https://") && !strings.HasPrefix(splitRepo, "ssh://") && !strings.HasPrefix(splitRepo, "git://") && !strings.HasPrefix(splitRepo, "git@")
		repo := splitRepo
		if httpsPrefixed {
			repo = "https://" + splitRepo
		}
		actualRef := info.committish
		if actualRef == nil {
			actualRef = ref
		}
		return &GitSource{Repo: repo, Host: info.domain, Path: info.user + "/" + info.project, Ref: actualRef, Pinned: info.committish != nil || ref != nil}
	}
	return parseGenericGitURL(url)
}

func IsLocalPath(value string) bool {
	trimmed := strings.TrimSpace(value)
	for _, prefix := range []string{"npm:", "git:", "github:", "http:", "https:", "ssh:"} {
		if strings.HasPrefix(trimmed, prefix) {
			return false
		}
	}
	return true
}

func ParseNpmSpec(spec string) (string, *string) {
	start := 0
	if len(spec) > 0 {
		start = 1
	}
	offset := strings.IndexByte(spec[start:], '@')
	if offset < 0 {
		return spec, nil
	}
	index := start + offset
	if index == 0 || index >= len(spec)-1 {
		return spec, nil
	}
	version := spec[index+1:]
	return spec[:index], &version
}

func ParsePackageSource(source string) ParsedSource {
	if spec, ok := strings.CutPrefix(source, "npm:"); ok {
		spec = strings.TrimSpace(spec)
		name, version := ParseNpmSpec(spec)
		return ParsedSource{Kind: "npm", Npm: &NpmSource{Spec: spec, Name: name, Pinned: version != nil}}
	}
	if IsLocalPath(source) {
		return ParsedSource{Kind: "local", Local: &LocalSource{Path: source}}
	}
	if git := ParseGitURL(source); git != nil {
		return ParsedSource{Kind: "git", Git: git}
	}
	return ParsedSource{Kind: "local", Local: &LocalSource{Path: source}}
}

func LexicalResolve(base, input string) string {
	if !filepath.IsAbs(input) && base != "" {
		input = base + "/" + input
	}
	absolute := filepath.IsAbs(input)
	var components []string
	for _, component := range strings.Split(input, "/") {
		switch component {
		case "", ".":
		case "..":
			if len(components) > 0 {
				components = components[:len(components)-1]
			}
		default:
			components = append(components, component)
		}
	}
	resolved := strings.Join(components, "/")
	if absolute {
		return "/" + resolved
	}
	return resolved
}

func PathRelative(from, to string) string {
	from = filepath.Clean(from)
	to = filepath.Clean(to)
	if from == to {
		return ""
	}
	relative, err := filepath.Rel(from, to)
	if err != nil {
		return to
	}
	return filepath.ToSlash(relative)
}
