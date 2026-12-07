package core

import (
	"fmt"
	"gopkg.in/yaml.v3"
	"strings"
)

func normalizeFrontmatterNewlines(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(strings.TrimLeft(s, "\ufeff"), "\r\n", "\n"), "\r", "\n")
}
func extractFrontmatter(s string) (*string, string) {
	n := normalizeFrontmatterNewlines(s)
	if !strings.HasPrefix(n, "---") {
		return nil, n
	}
	i := strings.Index(n[3:], "\n---")
	if i < 0 {
		return nil, n
	}
	if i+3 < 4 || i+7 > len(n) {
		return nil, n
	}
	y := n[4 : i+3]
	if y == "" {
		return nil, n
	}
	b := strings.TrimSpace(n[i+7:])
	return &y, b
}

// ParseFrontmatter parses a YAML header and returns its body.
func ParseFrontmatter(s string) (map[string]any, string, error) {
	y, b := extractFrontmatter(s)
	if y == nil {
		return map[string]any{}, b, nil
	}
	var node yaml.Node
	if err := yaml.Unmarshal([]byte(*y), &node); err != nil {
		return nil, b, fmt.Errorf("parse frontmatter: %w", err)
	}
	// serde_yaml leaves implicit timestamps as strings rather than resolving them
	// to time values as yaml.v3 does.
	var preserveTimestamps func(*yaml.Node)
	preserveTimestamps = func(n *yaml.Node) {
		if n.Kind == yaml.ScalarNode && n.Tag == "!!timestamp" && n.Style&yaml.TaggedStyle == 0 {
			n.Tag = "!!str"
		}
		for _, child := range n.Content {
			preserveTimestamps(child)
		}
	}
	preserveTimestamps(&node)
	var v any
	if err := node.Decode(&v); err != nil {
		return nil, b, fmt.Errorf("parse frontmatter: %w", err)
	}
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return map[string]any{}, b, nil
	}
	return m, b, nil
}
func StripFrontmatter(s string) string { _, b := extractFrontmatter(s); return b }
