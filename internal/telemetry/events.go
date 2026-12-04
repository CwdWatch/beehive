package telemetry

import (
	"strings"
)

type RunTrigger uint8

const (
	RunTriggerPrompt RunTrigger = iota
	RunTriggerContinuation
	RunTriggerUnknown
)

func (v RunTrigger) AsStr() string {
	switch v {
	case RunTriggerPrompt:
		return "prompt"
	case RunTriggerContinuation:
		return "continuation"
	case RunTriggerUnknown:
		return "unknown"
	}
	return "unknown"
}

type ToolCategory uint8

const (
	ToolCategoryRead ToolCategory = iota
	ToolCategoryWrite
	ToolCategoryEdit
	ToolCategoryBash
	ToolCategoryGrep
	ToolCategoryFind
	ToolCategoryLs
	ToolCategoryIpython
	ToolCategoryMcp
	ToolCategoryCustom
	ToolCategoryUnknown
)

func ToolCategoryFromToolName(name string) ToolCategory {
	n := strings.ToLower(name)
	parts := strings.FieldsFunc(n, func(r rune) bool { return r == ':' || r == '_' })
	c := ""
	if len(parts) > 0 {
		c = parts[0]
	}
	switch c {
	case "read":
		return ToolCategoryRead
	case "write":
		return ToolCategoryWrite
	case "edit":
		return ToolCategoryEdit
	case "bash":
		return ToolCategoryBash
	case "grep":
		return ToolCategoryGrep
	case "find":
		return ToolCategoryFind
	case "ls":
		return ToolCategoryLs
	case "python", "ipython":
		return ToolCategoryIpython
	case "mcp":
		return ToolCategoryMcp
	case "":
		return ToolCategoryUnknown
	default:
		return ToolCategoryCustom
	}
}
func (v ToolCategory) AsStr() string {
	switch v {
	case ToolCategoryRead:
		return "read"
	case ToolCategoryWrite:
		return "write"
	case ToolCategoryEdit:
		return "edit"
	case ToolCategoryBash:
		return "bash"
	case ToolCategoryGrep:
		return "grep"
	case ToolCategoryFind:
		return "find"
	case ToolCategoryLs:
		return "ls"
	case ToolCategoryIpython:
		return "ipython"
	case ToolCategoryMcp:
		return "mcp"
	case ToolCategoryCustom:
		return "custom"
	case ToolCategoryUnknown:
		return "unknown"
	}
	return "unknown"
}
