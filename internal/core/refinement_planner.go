package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

const (
	REFINEMENT_MAX_OUTPUT_TOKENS         uint64 = 32000
	AUTO_REFINE_REVIEW_MAX_OUTPUT_TOKENS uint64 = 4096
	REFINEMENT_CONTEXT_OVERHEAD_TOKENS   uint64 = 1024
	TRUNCATED_JSON_ERROR                        = "the model stopped before completing its JSON object. This usually means the output budget was exhausted; retry with a smaller request."
)
const REFINEMENT_SYSTEM_PROMPT = `You are Beehive's /refine continual harness subsystem. Return JSON only with summary, rationale, expectedOutcome, and edits. Edits create, update, or delete prompt, memory, skill, subagent, or factory entries. Prefer small evidence-backed changes in the requested scope.`
const AUTO_REFINE_REVIEW_SYSTEM_PROMPT = `You are Beehive's automatic /refine review gate. Decide whether the trajectory contains evidence useful to future turns. Return JSON with shouldRefine, rationale, and optional instructions.`

type RefinementEdit struct {
	Action    RefinementAction `json:"action"`
	Kind      RefinementKind   `json:"kind"`
	ID        string           `json:"id,omitempty"`
	Title     string           `json:"title,omitempty"`
	Content   string           `json:"content,omitempty"`
	Path      string           `json:"path,omitempty"`
	Reference map[string]any   `json:"reference,omitempty"`
	Arguments map[string]any   `json:"arguments,omitempty"`
	Metadata  map[string]any   `json:"metadata,omitempty"`
	Reason    string           `json:"reason,omitempty"`
}
type RefinementProposal struct {
	Summary         string           `json:"summary"`
	Rationale       string           `json:"rationale"`
	ExpectedOutcome string           `json:"expectedOutcome"`
	Edits           []RefinementEdit `json:"edits"`
}
type ApplyOptions struct {
	ID             string
	RollbackOf     *string
	Scope          *HarnessScope
	BaselineState  *HarnessState
	FactoryEnabled bool
}

func IsIncompleteJSON(s string) bool {
	depth := 0
	quoted, escape := false, false
	for _, r := range s {
		if quoted {
			if escape {
				escape = false
			} else if r == '\\' {
				escape = true
			} else if r == '"' {
				quoted = false
			}
			continue
		}
		if r == '"' {
			quoted = true
		} else if r == '{' || r == '[' {
			depth++
		} else if r == '}' || r == ']' {
			depth--
		}
	}
	return quoted || depth > 0
}
func ExtractJSONObject(text string) (json.RawMessage, error) {
	start := strings.Index(text, "{")
	if start < 0 {
		return nil, fmt.Errorf("no JSON object found")
	}
	quoted, escape := false, false
	depth := 0
	for i := start; i < len(text); i++ {
		c := text[i]
		if quoted {
			if escape {
				escape = false
			} else if c == '\\' {
				escape = true
			} else if c == '"' {
				quoted = false
			}
			continue
		}
		if c == '"' {
			quoted = true
		} else if c == '{' {
			depth++
		} else if c == '}' {
			depth--
			if depth == 0 {
				var v map[string]json.RawMessage
				if err := json.Unmarshal([]byte(text[start:i+1]), &v); err != nil {
					return nil, err
				}
				return json.RawMessage(text[start : i+1]), nil
			}
		}
	}
	if IsIncompleteJSON(text[start:]) {
		return nil, fmt.Errorf("%s", TRUNCATED_JSON_ERROR)
	}
	return nil, fmt.Errorf("invalid JSON object")
}
func NormalizeRefinementProposal(v json.RawMessage) RefinementProposal {
	var p RefinementProposal
	_ = json.Unmarshal(v, &p)
	if p.Edits == nil {
		p.Edits = []RefinementEdit{}
	}
	return p
}
func ParseProposal(text string) (RefinementProposal, error) {
	v, e := ExtractJSONObject(text)
	if e != nil {
		return RefinementProposal{}, e
	}
	p := NormalizeRefinementProposal(v)
	return p, nil
}
func RefinementSlug(raw, fallback string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(raw) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}
func ApplyRefinementProposal(state *HarnessState, p RefinementProposal, o ApplyOptions) RefinementResult {
	result := RefinementResult{ID: o.ID, Summary: p.Summary, Rationale: p.Rationale, ExpectedOutcome: p.ExpectedOutcome, AppliedEdits: []AppliedRefinementEdit{}, RollbackOf: o.RollbackOf, Scope: o.Scope, CreatedAt: nowRefinementISO()}
	for _, edit := range p.Edits {
		row := AppliedRefinementEdit{Action: edit.Action, Kind: edit.Kind, ID: edit.ID}
		entries, ok := state.Entries[edit.Kind]
		if !ok {
			entries = map[string]HarnessEntry{}
			state.Entries[edit.Kind] = entries
		}
		switch edit.Action {
		case RefinementActionCreate:
			if edit.Kind == RefinementKindFactory && !o.FactoryEnabled {
				row.Reason = FACTORY_DISABLED_MESSAGE
				break
			}
			id := edit.ID
			if id == "" {
				id = RefinementSlug(edit.Title, "entry")
			}
			if _, exists := entries[id]; exists {
				row.Reason = "entry already exists"
				break
			}
			scope := HarnessScopeLocal
			if o.Scope != nil {
				scope = *o.Scope
			}
			entries[id] = HarnessEntry{ID: id, Kind: edit.Kind, Title: edit.Title, Content: edit.Content, Path: edit.Path, Scope: &scope, Reference: edit.Reference, Arguments: edit.Arguments, Metadata: edit.Metadata, Source: "refine", CreatedAt: nowRefinementISO(), UpdatedAt: nowRefinementISO(), Version: 1}
			row.ID = id
			row.Applied = true
		case RefinementActionUpdate:
			if edit.Kind == RefinementKindFactory && !o.FactoryEnabled {
				row.Reason = FACTORY_DISABLED_MESSAGE
				break
			}
			entry, exists := entries[edit.ID]
			if !exists {
				row.Reason = "entry not found"
				break
			}
			if edit.Title != "" {
				entry.Title = edit.Title
			}
			if edit.Content != "" {
				entry.Content = edit.Content
			}
			if edit.Path != "" {
				entry.Path = edit.Path
			}
			if edit.Reference != nil {
				entry.Reference = edit.Reference
			}
			if edit.Arguments != nil {
				entry.Arguments = edit.Arguments
			}
			if edit.Metadata != nil {
				entry.Metadata = edit.Metadata
			}
			entry.Version++
			entry.UpdatedAt = nowRefinementISO()
			entries[edit.ID] = entry
			row.Applied = true
		case RefinementActionDelete:
			if _, exists := entries[edit.ID]; !exists {
				row.Reason = "entry not found"
				break
			}
			delete(entries, edit.ID)
			row.Applied = true
		}
		result.AppliedEdits = append(result.AppliedEdits, row)
	}
	return result
}
func RollbackProposal(r RefinementResult) RefinementProposal {
	p := RefinementProposal{Summary: "Rollback " + r.ID, Edits: []RefinementEdit{}}
	for i := len(r.AppliedEdits) - 1; i >= 0; i-- {
		e := r.AppliedEdits[i]
		if e.Applied {
			switch e.Action {
			case RefinementActionCreate:
				p.Edits = append(p.Edits, RefinementEdit{Action: RefinementActionDelete, Kind: e.Kind, ID: e.ID})
			case RefinementActionDelete, RefinementActionUpdate:
			}
		}
	}
	return p
}
func RefinementRequest(modelMax, contextWindow uint64, input string) (uint64, string, error) {
	available := contextWindow - REFINEMENT_CONTEXT_OVERHEAD_TOKENS
	if contextWindow <= REFINEMENT_CONTEXT_OVERHEAD_TOKENS {
		return 0, "", fmt.Errorf("model context window is too small")
	}
	budget := available / 4
	if budget > REFINEMENT_MAX_OUTPUT_TOKENS {
		budget = REFINEMENT_MAX_OUTPUT_TOKENS
	}
	if modelMax > 0 && modelMax < budget {
		budget = modelMax
	}
	if budget == 0 {
		return 0, "", fmt.Errorf("model output budget is empty")
	}
	return budget, input, nil
}
