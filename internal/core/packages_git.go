package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func GitInstallPath(source GitSource, scope SourceScope, cwd, agentDir string) string {
	switch scope {
	case TemporaryScope:
		return filepath.Join(os.TempDir(), "beehive", "git", source.Host, filepath.FromSlash(source.Path))
	case ProjectScope:
		return filepath.Join(cwd, ".beehive", "git", source.Host, filepath.FromSlash(source.Path))
	default:
		return filepath.Join(agentDir, "git", source.Host, filepath.FromSlash(source.Path))
	}
}
func GitInstallRoot(scope SourceScope, cwd, agentDir string) string {
	switch scope {
	case TemporaryScope:
		return ""
	case ProjectScope:
		return filepath.Join(cwd, ".beehive", "git")
	default:
		return filepath.Join(agentDir, "git")
	}
}
func InstallGit(source GitSource, scope SourceScope, cwd, agentDir string, npmCommand []string) error {
	target := GitInstallPath(source, scope, cwd, agentDir)
	if _, e := os.Stat(target); e == nil {
		return nil
	}
	if root := GitInstallRoot(scope, cwd, agentDir); root != "" {
		if e := EnsureGitignore(root); e != nil {
			return e
		}
	}
	if e := os.MkdirAll(filepath.Dir(target), 0755); e != nil {
		return e
	}
	if e := RunCommand("git", []string{"clone", source.Repo, target}, ""); e != nil {
		return e
	}
	if source.Ref != nil {
		if e := RunCommand("git", []string{"checkout", *source.Ref}, target); e != nil {
			return e
		}
	}
	if _, e := os.Stat(filepath.Join(target, "package.json")); e == nil {
		program, args := NpmCommand(npmCommand)
		args = append(args, GitDependencyInstallArgs(npmCommand)...)
		if e := RunCommand(program, args, target); e != nil {
			return e
		}
	}
	return nil
}
func gitUpdateTarget(dir string) (string, []string) {
	up, _ := RunCommandCapture("git", []string{"rev-parse", "--abbrev-ref", "@{upstream}"}, dir, time.Duration(NetworkTimeoutMS)*time.Millisecond, nil)
	if b, ok := strings.CutPrefix(strings.TrimSpace(up), "origin/"); ok && b != "" {
		return "@{upstream}", []string{"fetch", "--prune", "--no-tags", "origin", "+refs/heads/" + b + ":refs/remotes/origin/" + b}
	}
	_ = RunCommand("git", []string{"remote", "set-head", "origin", "-a"}, dir)
	ref, _ := RunCommandCapture("git", []string{"symbolic-ref", "refs/remotes/origin/HEAD"}, dir, time.Duration(NetworkTimeoutMS)*time.Millisecond, nil)
	branch := strings.TrimPrefix(strings.TrimSpace(ref), "refs/remotes/origin/")
	spec := "+HEAD:refs/remotes/origin/HEAD"
	if branch != "" {
		spec = "+refs/heads/" + branch + ":refs/remotes/origin/" + branch
	}
	return "origin/HEAD", []string{"fetch", "--prune", "--no-tags", "origin", spec}
}
func UpdateGit(source GitSource, scope SourceScope, cwd, agentDir string, npmCommand []string) error {
	target := GitInstallPath(source, scope, cwd, agentDir)
	if _, e := os.Stat(target); os.IsNotExist(e) {
		return InstallGit(source, scope, cwd, agentDir, npmCommand)
	}
	ref, args := gitUpdateTarget(target)
	if e := RunCommand("git", args, target); e != nil {
		return e
	}
	local, e := RunCommandCapture("git", []string{"rev-parse", "HEAD"}, target, time.Duration(NetworkTimeoutMS)*time.Millisecond, nil)
	if e != nil {
		return e
	}
	remote, e := RunCommandCapture("git", []string{"rev-parse", ref}, target, time.Duration(NetworkTimeoutMS)*time.Millisecond, nil)
	if e != nil {
		return e
	}
	if local == remote {
		return nil
	}
	if e = RunCommand("git", []string{"reset", "--hard", ref}, target); e != nil {
		return e
	}
	if e = RunCommand("git", []string{"clean", "-fdx"}, target); e != nil {
		return e
	}
	if _, e = os.Stat(filepath.Join(target, "package.json")); e == nil {
		p, a := NpmCommand(npmCommand)
		a = append(a, GitDependencyInstallArgs(npmCommand)...)
		return RunCommand(p, a, target)
	}
	return nil
}
func RemoveGit(source GitSource, scope SourceScope, cwd, agentDir string) error {
	target := GitInstallPath(source, scope, cwd, agentDir)
	if e := os.RemoveAll(target); e != nil {
		return e
	}
	root := GitInstallRoot(scope, cwd, agentDir)
	if root == "" {
		return nil
	}
	cur := filepath.Dir(target)
	for cur != root && strings.HasPrefix(cur, root+string(filepath.Separator)) {
		entries, e := os.ReadDir(cur)
		if e != nil || len(entries) > 0 {
			return nil
		}
		if e = os.Remove(cur); e != nil {
			return fmt.Errorf("remove empty git parent %s: %w", cur, e)
		}
		cur = filepath.Dir(cur)
	}
	return nil
}
