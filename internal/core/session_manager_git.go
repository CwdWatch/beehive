package core

import (
	"os/exec"
	"strings"
)

// GitContext captures the independently available repository metadata.
type GitContext struct {
	RepoURL *string `json:"repoUrl,omitempty"`
	Commit  *string `json:"commit,omitempty"`
	Branch  *string `json:"branch,omitempty"`
}

// CaptureGitContext probes the git commit, current branch and origin URL concurrently.
func CaptureGitContext(cwd string) *GitContext {
	args := [][]string{{"rev-parse", "HEAD"}, {"branch", "--show-current"}, {"remote", "get-url", "origin"}}
	type result struct {
		i int
		s *string
	}
	ch := make(chan result, 3)
	for i, a := range args {
		go func(i int, a []string) {
			cmd := exec.Command("git", append([]string{"--no-optional-locks"}, a...)...)
			cmd.Dir = cwd
			out, e := cmd.Output()
			if e != nil {
				ch <- result{i, nil}
				return
			}
			v := strings.TrimSpace(string(out))
			if v == "" {
				ch <- result{i, nil}
				return
			}
			ch <- result{i, &v}
		}(i, a)
	}
	vals := make([]*string, 3)
	for range args {
		v := <-ch
		vals[v.i] = v.s
	}
	if vals[0] == nil && vals[1] == nil && vals[2] == nil {
		return nil
	}
	return &GitContext{Commit: vals[0], Branch: vals[1], RepoURL: vals[2]}
}
