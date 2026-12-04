package core

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

const ConfigDirName = ".beehive"

func GitInstallPath(source GitSource, scope SourceScope, cwd, agentDir string) string {
	switch scope {
	case TemporaryScope:
		return temporaryPackageDir("git-"+source.Host, source.Path)
	case ProjectScope:
		return filepath.Join(cwd, ConfigDirName, "git", source.Host, source.Path)
	default:
		return filepath.Join(agentDir, "git", source.Host, source.Path)
	}
}
func GitInstallRoot(scope SourceScope, cwd, agentDir string) *string {
	var p string
	switch scope {
	case TemporaryScope:
		return nil
	case ProjectScope:
		p = filepath.Join(cwd, ConfigDirName, "git")
	default:
		p = filepath.Join(agentDir, "git")
	}
	return &p
}
func InstallGit(source GitSource, scope SourceScope, cwd, agentDir string, npmCommand []string) error {
	target := GitInstallPath(source, scope, cwd, agentDir)
	if _, e := os.Stat(target); e == nil {
		return nil
	}
	if root := GitInstallRoot(scope, cwd, agentDir); root != nil {
		if e := EnsureGitignore(*root); e != nil {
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

type gitUpdateTarget struct {
	ref   string
	fetch []string
}

func localGitUpdateTarget(dir string) gitUpdateTarget {
	timeout := time.Duration(NetworkTimeoutMS) * time.Millisecond
	upstream, e := RunCommandCapture("git", []string{"rev-parse", "--abbrev-ref", "@{upstream}"}, dir, timeout, nil)
	if e == nil {
		branch, ok := strings.CutPrefix(upstream, "origin/")
		if ok && branch != "" {
			return gitUpdateTarget{"@{upstream}", []string{"fetch", "--prune", "--no-tags", "origin", "+refs/heads/" + branch + ":refs/remotes/origin/" + branch}}
		}
	}
	_ = RunCommand("git", []string{"remote", "set-head", "origin", "-a"}, dir)
	head, _ := RunCommandCapture("git", []string{"symbolic-ref", "refs/remotes/origin/HEAD"}, dir, timeout, nil)
	branch := strings.TrimPrefix(strings.TrimSpace(head), "refs/remotes/origin/")
	if branch != "" {
		return gitUpdateTarget{"origin/HEAD", []string{"fetch", "--prune", "--no-tags", "origin", "+refs/heads/" + branch + ":refs/remotes/origin/" + branch}}
	}
	return gitUpdateTarget{"origin/HEAD", []string{"fetch", "--prune", "--no-tags", "origin", "+HEAD:refs/remotes/origin/HEAD"}}
}
func UpdateGit(source GitSource, scope SourceScope, cwd, agentDir string, npmCommand []string) error {
	target := GitInstallPath(source, scope, cwd, agentDir)
	if _, e := os.Stat(target); os.IsNotExist(e) {
		return InstallGit(source, scope, cwd, agentDir, npmCommand)
	}
	update := localGitUpdateTarget(target)
	if e := RunCommand("git", update.fetch, target); e != nil {
		return e
	}
	timeout := time.Duration(NetworkTimeoutMS) * time.Millisecond
	local, e := RunCommandCapture("git", []string{"rev-parse", "HEAD"}, target, timeout, nil)
	if e != nil {
		return e
	}
	remote, e := RunCommandCapture("git", []string{"rev-parse", update.ref}, target, timeout, nil)
	if e != nil {
		return e
	}
	if local == remote {
		return nil
	}
	if e = RunCommand("git", []string{"reset", "--hard", update.ref}, target); e != nil {
		return e
	}
	if e = RunCommand("git", []string{"clean", "-fdx"}, target); e != nil {
		return e
	}
	if _, e = os.Stat(filepath.Join(target, "package.json")); e == nil {
		program, args := NpmCommand(npmCommand)
		args = append(args, GitDependencyInstallArgs(npmCommand)...)
		return RunCommand(program, args, target)
	}
	return nil
}
func RemoveGit(source GitSource, scope SourceScope, cwd, agentDir string) error {
	target := GitInstallPath(source, scope, cwd, agentDir)
	if e := os.RemoveAll(target); e != nil {
		return e
	}
	root := GitInstallRoot(scope, cwd, agentDir)
	if root == nil {
		return nil
	}
	current := filepath.Dir(target)
	for current != *root && strings.HasPrefix(current, *root+string(os.PathSeparator)) {
		entries, e := os.ReadDir(current)
		if e != nil {
			if os.IsNotExist(e) {
				current = filepath.Dir(current)
				continue
			}
			break
		}
		if len(entries) > 0 {
			break
		}
		if e = os.Remove(current); e != nil {
			break
		}
		current = filepath.Dir(current)
	}
	return nil
}
