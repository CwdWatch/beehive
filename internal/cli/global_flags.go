package cli

import (
	"strings"
)

var GlobalValueFlags = []string{"--mode", "--daemon-socket", "--provider", "--model", "--api-key", "--cwd", "--system-prompt", "--append-system-prompt", "--fork", "--session-dir", "--models", "--thinking", "--skill", "--prompt-template", "--autonomous-gate", "--autonomous-gate-retries", "--autonomous-gate-timeout-ms", "--autonomous-max-continuations", "--autonomous-max-turns", "--autonomous-max-tokens", "--autonomous-timeout-ms"}
var PromptRunFlags = []string{"--print", "-p", "--system-prompt", "--append-system-prompt"}

type FirstPositionalArgument struct {
	Index          int
	Value          string
	AfterSeparator bool
}

func containsString(a []string, s string) bool {
	for _, v := range a {
		if v == s {
			return true
		}
	}
	return false
}
func consumesFollowing(a []string, i int) bool {
	if i+1 >= len(a) || a[i+1] == "--" {
		return false
	}
	arg, next := a[i], a[i+1]
	if containsString(GlobalValueFlags, arg) {
		if arg == "--system-prompt" || arg == "--append-system-prompt" {
			return true
		}
		if arg == "--goal" || arg == "--autonomous-gate" {
			return !strings.HasPrefix(next, "--")
		}
		return !strings.HasPrefix(next, "-")
	}
	if arg == "--resume" || arg == "-r" {
		return !strings.HasPrefix(next, "-") && !strings.HasPrefix(next, "@")
	}
	if arg == "--print" || arg == "-p" {
		return !strings.HasPrefix(next, "@") && (!strings.HasPrefix(next, "-") || strings.HasPrefix(next, "---"))
	}
	return strings.HasPrefix(arg, "--") && !strings.Contains(arg, "=") && !containsString([]string{"--help", "--version", "--continue", "--no-session", "--no-skills", "--no-prompt-templates", "--no-context-files", "--autonomous", "--verbose", "--offline"}, arg) && !strings.HasPrefix(next, "-") && !strings.HasPrefix(next, "@")
}
func FindFirstPositionalArgument(a []string) *FirstPositionalArgument {
	for i := 0; i < len(a); i++ {
		if a[i] == "--" {
			if i+1 < len(a) {
				return &FirstPositionalArgument{i + 1, a[i+1], true}
			}
			return nil
		}
		if strings.HasPrefix(a[i], "-") {
			if consumesFollowing(a, i) {
				i++
			}
			continue
		}
		return &FirstPositionalArgument{i, a[i], false}
	}
	return nil
}
func IsCommandPositional(p *FirstPositionalArgument, commands, removed map[string]bool) bool {
	return p != nil && !p.AfterSeparator && (commands[p.Value] || removed[p.Value])
}
func RotateGlobalFlagsBeforeCommand(a []string, commands, removed map[string]bool) []string {
	p := FindFirstPositionalArgument(a)
	if p == nil || p.Index == 0 || !IsCommandPositional(p, commands, removed) {
		return append([]string(nil), a...)
	}
	for _, v := range a[:p.Index] {
		if containsString(PromptRunFlags, v) || v == "--version" || v == "-v" {
			return append([]string(nil), a...)
		}
	}
	out := []string{p.Value}
	rest := a[p.Index+1:]
	sep := -1
	for i, v := range rest {
		if v == "--" {
			sep = i
			break
		}
	}
	if sep < 0 {
		out = append(out, rest...)
		out = append(out, a[:p.Index]...)
	} else {
		out = append(out, rest[:sep]...)
		out = append(out, a[:p.Index]...)
		out = append(out, rest[sep:]...)
	}
	return out
}
func ExtractHelpCommandPath(a []string, from int) []string {
	var path []string
	for i := from; i < len(a); i++ {
		x := a[i]
		if x == "--" {
			return nil
		}
		if x == "--help" || x == "-h" {
			if len(path) == 0 {
				return nil
			}
			return path
		}
		if strings.HasPrefix(x, "-") {
			if consumesFollowing(a, i) {
				i++
			}
			continue
		}
		path = append(path, x)
	}
	if len(path) == 0 {
		return nil
	}
	return path
}
