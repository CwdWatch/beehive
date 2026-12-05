package telemetry

import "strings"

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
	// Rust uses to_ascii_lowercase and split(...).next(): preserve non-ASCII
	// bytes and treat only the first separator as a split, including an empty prefix.
	b := []byte(name)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	n := string(b)
	if i := strings.IndexAny(n, ":_"); i >= 0 {
		n = n[:i]
	}
	c := n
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

type OnboardingStage struct {
	OnboardingID                           string
	Stage                                  string
	Outcome                                string
	DurationMS                             *uint64
	AuthCategory, EntryReason, TimingScope *string
}

func (v OnboardingStage) Track(c *TelemetryClient) {
	p := NewProperties()
	p.Set("onboarding_id", v.OnboardingID)
	p.Set("stage", v.Stage)
	p.Set("outcome", v.Outcome)
	if v.DurationMS != nil {
		p.Set("duration_ms", *v.DurationMS)
	}
	if v.AuthCategory != nil {
		p.Set("auth_category", *v.AuthCategory)
	}
	if v.EntryReason != nil {
		p.Set("entry_reason", *v.EntryReason)
	}
	if v.TimingScope != nil {
		p.Set("timing_scope", *v.TimingScope)
	}
	c.Track("onboarding stage", p)
}

type AgentStartupStage struct {
	Stage, Outcome           string
	DurationMS               *uint64
	StartupKind, TimingScope *string
}

func (v AgentStartupStage) Track(c *TelemetryClient) {
	if v.DurationMS == nil {
		return
	}
	p := NewProperties()
	p.Set("stage", v.Stage)
	p.Set("outcome", v.Outcome)
	p.Set("duration_ms", *v.DurationMS)
	if v.StartupKind != nil {
		p.Set("startup_kind", *v.StartupKind)
	}
	if v.TimingScope != nil {
		p.Set("timing_scope", *v.TimingScope)
	}
	c.Track("agent startup stage", p)
}

// WebCredentialFlowFinished records one completed web credential flow.
type WebCredentialFlowFinished struct {
	Flow, Outcome string
}

func (v WebCredentialFlowFinished) Track(c *TelemetryClient) {
	p := NewProperties()
	p.Set("flow", v.Flow)
	p.Set("outcome", v.Outcome)
	c.Track("web credential flow finished", p)
}
