package core

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

type RefineOptions struct {
	Global       bool
	Group        bool
	GroupName    *string
	Instructions *string
	RollbackID   *string
}

func (o RefineOptions) RequestedScope() HarnessScope {
	if o.Group {
		return HarnessScopeGroup
	}
	if o.Global {
		return HarnessScopeGlobal
	}
	return HarnessScopeLocal
}

type RefinementPlan struct {
	Proposal      RefinementProposal
	ID            string
	RollbackOf    *string
	RollbackScope *HarnessScope
}
type AutoRefineReview struct {
	ShouldRefine bool    `json:"shouldRefine"`
	Rationale    string  `json:"rationale"`
	Instructions *string `json:"instructions,omitempty"`
}
type AutoRefineReviewContext struct {
	Reason               string
	TurnsSinceLastReview uint32
}

func GenerateRefinementID() string { return "refine_" + time.Now().UTC().Format("20060102150405.000") }
func OverviewForPrompt(s *HarnessState) string {
	var b strings.Builder
	for _, k := range REFINEMENT_KINDS {
		rows := s.Entries[RefinementKind(k)]
		fmt.Fprintf(&b, "%s: %d\n", k, len(rows))
		ids := make([]string, 0, len(rows))
		for id := range rows {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for i, id := range ids {
			if i >= 40 {
				fmt.Fprintf(&b, "- +%d more %s entries\n", len(ids)-40, k)
				break
			}
			e := rows[id]
			scope := "global"
			if e.Scope != nil {
				scope = string(*e.Scope)
			}
			content := strings.Join(strings.Fields(e.Content), " ")
			if len(content) > 240 {
				content = content[:240]
			}
			fmt.Fprintf(&b, "- [%s:%s] %s (%s, v%d): %s\n", scope, e.ID, e.Title, e.Path, e.Version, content)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
func HistoryForPrompt(h []RefinementResult) string {
	if len(h) == 0 {
		return "No prior refinement history."
	}
	if len(h) > 20 {
		h = h[len(h)-20:]
	}
	var b strings.Builder
	for _, r := range h {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "[%s] %s\nExpected outcome: %s", r.ID, r.Summary, r.ExpectedOutcome)
	}
	return b.String()
}
func ApplyRefinementPlan(s *HarnessState, p RefinementPlan, o RefineOptions, baseline *HarnessState, factoryEnabled bool) RefinementResult {
	scope := o.RequestedScope()
	if p.RollbackScope != nil {
		scope = *p.RollbackScope
	}
	return ApplyRefinementProposal(s, p.Proposal, ApplyOptions{ID: p.ID, RollbackOf: p.RollbackOf, Scope: &scope, BaselineState: baseline, FactoryEnabled: factoryEnabled})
}
