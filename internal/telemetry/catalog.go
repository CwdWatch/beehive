package telemetry

import (
	"regexp"
	"strings"
)

var ErrorCategories = []string{"provider", "tool", "runtime", "validation", "unknown"}
var ToolCategories = []string{"read", "write", "edit", "bash", "grep", "find", "ls", "ipython", "mcp", "custom", "unknown"}
var RunTriggers = []string{"prompt", "continuation", "unknown"}
var RunOutcomes = []string{"success", "error", "aborted"}
var StopReasons = []string{"stop", "length", "toolUse", "error", "aborted", "unknown"}

type PropKind string

const (
	PropString  PropKind = "string"
	PropNumber  PropKind = "number"
	PropBoolean PropKind = "boolean"
)

type PropertyRule struct {
	Kind     PropKind
	Required bool
}
type EventRule struct {
	Name       string
	Properties map[string]PropertyRule
	Since      uint64
}

var rules = map[string]EventRule{}

func Catalog() []EventRule {
	out := make([]EventRule, 0, len(rules))
	for _, r := range rules {
		out = append(out, r)
	}
	return out
}
func Lookup(name string) (EventRule, bool)             { r, ok := rules[name]; return r, ok }
func FeatureOutcomeKey(feature, outcome string) string { return "feature_" + feature + "_" + outcome }
func InputStageKey(stage string) string                { return "input_" + stage }

var unsafeKey = regexp.MustCompile(`[^a-zA-Z0-9_]+`)

func Sanitize(name string, p Properties) int {
	removed := 0
	for k, v := range p {
		if unsafeKey.MatchString(k) || strings.HasPrefix(k, "prompt") || strings.Contains(strings.ToLower(k), "content") {
			delete(p, k)
			removed++
			continue
		}
		if !isPrimitive(v) {
			delete(p, k)
			removed++
		}
	}
	return removed
}
