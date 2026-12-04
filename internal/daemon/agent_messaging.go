package daemon

import (
	"path/filepath"
	"strings"
)

// FamilyIdentity records durable identifiers and the explicit parent edge.
type FamilyIdentity struct {
	ActiveSessionID       string
	SessionID             string
	SessionFile           string
	ParentActiveSessionID string
	ParentSessionID       string
	ParentSessionPath     string
	RLMDepth              uint64
}

// SameSessionFile first compares cleaned paths, then the durable filename stem.
func SameSessionFile(left, right string) bool {
	l, errL := filepath.Abs(filepath.Clean(left))
	r, errR := filepath.Abs(filepath.Clean(right))
	if errL == nil && errR == nil && l == r {
		return true
	}
	a := strings.TrimSuffix(filepath.Base(left), filepath.Ext(left))
	b := strings.TrimSuffix(filepath.Base(right), filepath.Ext(right))
	return a != "" && a == b
}

// RelationshipTo recognizes direct family edges; names never determine membership.
func (f FamilyIdentity) RelationshipTo(row FamilyIdentity) string {
	if f.ActiveSessionID != "" && row.ParentActiveSessionID == f.ActiveSessionID {
		return "child"
	}
	if f.SessionID != "" && row.ParentSessionID == f.SessionID {
		return "child"
	}
	if f.SessionFile != "" && row.ParentSessionPath != "" && row.RLMDepth > 0 && SameSessionFile(f.SessionFile, row.ParentSessionPath) {
		return "child"
	}
	if row.ActiveSessionID != "" && f.ParentActiveSessionID == row.ActiveSessionID {
		return "parent"
	}
	if row.SessionID != "" && f.ParentSessionID == row.SessionID {
		return "parent"
	}
	if row.SessionFile != "" && f.ParentSessionPath != "" && f.RLMDepth > 0 && SameSessionFile(row.SessionFile, f.ParentSessionPath) {
		return "parent"
	}
	if f.RLMDepth == row.RLMDepth && f.RLMDepth > 0 && ((f.ParentActiveSessionID != "" && f.ParentActiveSessionID == row.ParentActiveSessionID) || (f.ParentSessionID != "" && f.ParentSessionID == row.ParentSessionID) || (f.ParentSessionPath != "" && row.ParentSessionPath != "" && SameSessionFile(f.ParentSessionPath, row.ParentSessionPath))) {
		return "sibling"
	}
	return ""
}
