package core

import "strings"

type SessionSlashCommand struct {
	Name string
	Args string
	Text string
}
type RefineCommandOptions struct {
	Instructions *string
	RollbackID   *string
	Global       bool
}

func ParseSessionCommand(text string, sessionCommands map[string]bool) (SessionSlashCommand, bool) {
	trim := strings.TrimLeft(text, " \t")
	if strings.HasPrefix(trim, "/autonomous") && (len(trim) == 11 || trim[11] == ' ' || trim[11] == '\t') {
		return SessionSlashCommand{"autonomous", strings.TrimSpace(trim[11:]), text}, true
	}
	if !strings.HasPrefix(trim, "/") {
		return SessionSlashCommand{}, false
	}
	nameEnd := strings.IndexAny(trim, " \t")
	name, tail := trim, ""
	if nameEnd >= 0 {
		name, tail = trim[:nameEnd], strings.TrimSpace(trim[nameEnd:])
	}
	name = strings.TrimPrefix(name, "/")
	if !sessionCommands[name] {
		return SessionSlashCommand{}, false
	}
	return SessionSlashCommand{name, tail, text}, true
}
func ParseRefineCommandOptions(args string) (RefineCommandOptions, string) {
	rest := strings.TrimSpace(args)
	global := false
	if strings.HasPrefix(rest, "--global") && (len(rest) == 8 || rest[8] == ' ' || rest[8] == '\t') {
		global = true
		rest = strings.TrimSpace(rest[8:])
	}
	if rest == "rollback" {
		return RefineCommandOptions{}, "Usage: /refine rollback <refinement-id>"
	}
	if strings.HasPrefix(rest, "rollback ") || strings.HasPrefix(rest, "rollback\t") {
		id := strings.TrimSpace(rest[len("rollback"):])
		if id == "--global" {
			return RefineCommandOptions{}, "Usage: /refine rollback <refinement-id>"
		}
		if strings.HasSuffix(id, " --global") {
			global = true
			id = strings.TrimSpace(strings.TrimSuffix(id, " --global"))
		}
		if id == "" {
			return RefineCommandOptions{}, "Usage: /refine rollback <refinement-id>"
		}
		return RefineCommandOptions{RollbackID: &id, Global: global}, ""
	}
	if rest == "" {
		return RefineCommandOptions{Global: global}, ""
	}
	return RefineCommandOptions{Instructions: &rest, Global: global}, ""
}
