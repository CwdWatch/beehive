package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

type PromptSegmentState string

const (
	PromptDefault  PromptSegmentState = "default"
	PromptModified PromptSegmentState = "modified"
	PromptRemoved  PromptSegmentState = "removed"
	PromptAdded    PromptSegmentState = "added"
)

type SessionPromptSegment struct {
	Name, Body string
	State      PromptSegmentState
}
type PromptSegmentEdit struct{ Kind, Name, Body string }
type promptEdits struct {
	Defaults map[string]*string `json:"defaults"`
	Added    map[string]string  `json:"added"`
}
type SessionPrompt struct {
	base  SystemPromptBreakdown
	path  string
	edits promptEdits
}

func OpenSessionPrompt(base SystemPromptBreakdown, artifacts string) (*SessionPrompt, error) {
	s := &SessionPrompt{base: base, edits: promptEdits{map[string]*string{}, map[string]string{}}}
	if artifacts != "" {
		s.path = filepath.Join(artifacts, "prompt-segments.json")
		b, e := os.ReadFile(s.path)
		if e == nil {
			if e = json.Unmarshal(b, &s.edits); e != nil {
				return nil, fmt.Errorf("read prompt segments from %s: %w", s.path, e)
			}
		} else if !os.IsNotExist(e) {
			return nil, fmt.Errorf("open %s: %w", s.path, e)
		}
	}
	if s.edits.Defaults == nil {
		s.edits.Defaults = map[string]*string{}
	}
	if s.edits.Added == nil {
		s.edits.Added = map[string]string{}
	}
	return s, nil
}
func (s *SessionPrompt) Effective() string {
	if len(s.edits.Defaults) == 0 && len(s.edits.Added) == 0 {
		return s.base.Assembled
	}
	layers := []string{}
	for _, seg := range s.base.Segments {
		text := ""
		after := ""
		for _, p := range seg.NamedParts() {
			body := p[1]
			if v, ok := s.edits.Defaults[p[0]]; ok {
				if v == nil {
					continue
				}
				body = *v
			}
			text += after + body
			after = p[2]
		}
		if text != "" {
			layers = append(layers, text)
		}
	}
	keys := make([]string, 0, len(s.edits.Added))
	for k := range s.edits.Added {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, k := range keys {
		layers = append(layers, s.edits.Added[k])
	}
	return strings.Join(layers, "\n\n")
}
func (s *SessionPrompt) List() []SessionPromptSegment {
	out := []SessionPromptSegment{}
	for _, seg := range s.base.Segments {
		for _, p := range seg.NamedParts() {
			body, state := p[1], PromptDefault
			if v, ok := s.edits.Defaults[p[0]]; ok {
				if v == nil {
					state = PromptRemoved
				} else {
					body = *v
					state = PromptModified
				}
			}
			out = append(out, SessionPromptSegment{p[0], body, state})
		}
	}
	keys := []string{}
	for k := range s.edits.Added {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, k := range keys {
		out = append(out, SessionPromptSegment{k, s.edits.Added[k], PromptAdded})
	}
	return out
}
func (s *SessionPrompt) Edit(e PromptSegmentEdit) error {
	next := promptEdits{map[string]*string{}, map[string]string{}}
	for k, v := range s.edits.Defaults {
		if v == nil {
			next.Defaults[k] = nil
		} else {
			x := *v
			next.Defaults[k] = &x
		}
	}
	for k, v := range s.edits.Added {
		next.Added[k] = v
	}
	exists := false
	for _, seg := range s.base.Segments {
		for _, p := range seg.NamedParts() {
			if p[0] == e.Name {
				exists = true
			}
		}
	}
	switch e.Kind {
	case "add":
		if len(e.Name) < 1 || len(e.Name) > 80 {
			return fmt.Errorf("Use 1–80 lowercase letters, digits, or underscores for a segment name")
		}
		for _, r := range e.Name {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
				return fmt.Errorf("Use 1–80 lowercase letters, digits, or underscores for a segment name")
			}
		}
		_, added := next.Added[e.Name]
		_, persistedDefault := next.Defaults[e.Name]
		if exists || added || persistedDefault {
			return fmt.Errorf("Segment %s already exists", e.Name)
		}
		if strings.TrimSpace(e.Body) == "" {
			return fmt.Errorf("The segment body is empty")
		}
		next.Added[e.Name] = e.Body
	case "replace":
		if strings.TrimSpace(e.Body) == "" {
			return fmt.Errorf("The segment body is empty; use Remove instead")
		}
		if _, ok := next.Added[e.Name]; ok {
			next.Added[e.Name] = e.Body
		} else if !exists {
			return fmt.Errorf("Unknown prompt segment %s", e.Name)
		} else {
			v := e.Body
			next.Defaults[e.Name] = &v
		}
	case "remove":
		if _, ok := next.Added[e.Name]; ok {
			delete(next.Added, e.Name)
		} else if !exists {
			return fmt.Errorf("Unknown prompt segment %s", e.Name)
		} else {
			next.Defaults[e.Name] = nil
		}
	case "reset":
		if !exists {
			return fmt.Errorf("Unknown built-in prompt segment %s", e.Name)
		}
		delete(next.Defaults, e.Name)
	default:
		return fmt.Errorf("unknown prompt edit %s", e.Kind)
	}
	if s.path != "" {
		if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
			return err
		}
		b, err := json.MarshalIndent(next, "", "  ")
		if err != nil {
			return err
		}
		tmp := s.path + ".tmp"
		if err = os.WriteFile(tmp, types.LiteralSerdeJSONEscapes(b), 0600); err != nil {
			return err
		}
		if err = os.Rename(tmp, s.path); err != nil {
			return err
		}
	}
	s.edits = next
	return nil
}
func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
