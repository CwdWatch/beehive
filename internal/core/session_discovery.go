package core

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

type SessionHeaderInfo struct{ Path, ID, CWD string }
type ResolvedSession struct {
	Kind      string
	Path, CWD string
}
type SessionSelectorError struct {
	Kind, Selector string
	SuggestedID    *string
	Matches        []string
}

func (e *SessionSelectorError) Error() string {
	if e.Kind == "Ambiguous" {
		return fmt.Sprintf("Ambiguous saved session %q: matches %s", e.Selector, strings.Join(e.Matches, ", "))
	}
	return fmt.Sprintf("No session found matching '%s'", e.Selector)
}

// Message returns the CLI-facing error body.
func (e *SessionSelectorError) Message() string { return e.Error() }

// Suggestion returns the CLI suffix for a near-match suggestion.
func (e *SessionSelectorError) Suggestion() string {
	if e.SuggestedID == nil {
		return ""
	}
	return fmt.Sprintf(" Did you mean '%s'?", *e.SuggestedID)
}
func LooksLikeSessionPath(s string) bool {
	if strings.ContainsAny(s, "/\\") {
		return true
	}
	const suffix = ".jsonl"
	if len(s) < len(suffix) {
		return false
	}
	ext := s[len(s)-len(suffix):]
	for i := range len(ext) {
		c := ext[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != suffix[i] {
			return false
		}
	}
	return true
}
func normalizeSessionID(s string) string {
	return cases.Lower(language.Und).String(strings.ReplaceAll(s, "-", ""))
}
func ScanSessionHeaders(dir string) []SessionHeaderInfo {
	f, e := os.Open(dir)
	if e != nil {
		return nil
	}
	defer f.Close()
	// File.ReadDir preserves directory order, as Rust's read_dir does.
	entries, _ := f.ReadDir(-1)
	out := []SessionHeaderInfo{}
	for _, entry := range entries {
		p := filepath.Join(dir, entry.Name())
		if entry.Name() == ".jsonl" || filepath.Ext(entry.Name()) != ".jsonl" {
			continue
		}
		h, ok := ReadSessionHeader(p)
		if ok && h.CWD != "" {
			out = append(out, SessionHeaderInfo{p, h.ID, h.CWD})
		}
	}
	return out
}
func normalizedPath(p string) string {
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		if cwd, err := os.Getwd(); err == nil {
			p = cwd + "/" + p
		}
	}
	// Match Rust's Unix Path comparison without folding away parent components.
	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '/' })
	normalized := parts[:0]
	for _, part := range parts {
		if part != "." {
			normalized = append(normalized, part)
		}
	}
	prefix := ""
	if strings.HasPrefix(p, "/") {
		prefix = "/"
	}
	return prefix + strings.Join(normalized, "/")
}
func sameSessionCWD(h SessionHeaderInfo, cwd string) bool {
	return h.CWD != "" && normalizedPath(h.CWD) == normalizedPath(cwd)
}
func FindMostRecentSessionForCWD(dir, cwd string) *string {
	var selected string
	var newest time.Time
	for _, h := range ScanSessionHeaders(dir) {
		if !sameSessionCWD(h, cwd) {
			continue
		}
		info, e := os.Stat(h.Path)
		if e == nil && (selected == "" || info.ModTime().After(newest)) {
			newest = info.ModTime()
			selected = h.Path
		}
	}
	if selected == "" {
		return nil
	}
	return &selected
}
func hexID(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}
func selectorMatch(candidate, selector string) bool {
	c, s := normalizeSessionID(candidate), normalizeSessionID(selector)
	if hexID(c) && hexID(s) {
		return strings.HasPrefix(c, s) || strings.HasSuffix(c, s)
	}
	return strings.HasPrefix(candidate, selector)
}
func ResolveSessionPath(selector, cwd, dir string) (ResolvedSession, error) {
	if LooksLikeSessionPath(selector) {
		return ResolvedSession{"Path", selector, ""}, nil
	}
	all := ScanSessionHeaders(dir)
	local := []SessionHeaderInfo{}
	for _, h := range all {
		if sameSessionCWD(h, cwd) {
			local = append(local, h)
		}
	}
	norm := normalizeSessionID(selector)
	for _, tier := range [][]SessionHeaderInfo{local, all} {
		hits := []SessionHeaderInfo{}
		for _, h := range tier {
			if normalizeSessionID(h.ID) == norm {
				hits = append(hits, h)
			}
		}
		if len(hits) > 1 {
			return ResolvedSession{}, &SessionSelectorError{Kind: "Ambiguous", Selector: selector, Matches: ids(hits)}
		}
		if len(hits) == 1 {
			return resolvedFor(hits[0], cwd), nil
		}
	}
	for _, tier := range [][]SessionHeaderInfo{local, all} {
		hits := []SessionHeaderInfo{}
		for _, h := range tier {
			if selectorMatch(h.ID, selector) {
				hits = append(hits, h)
			}
		}
		if len(hits) > 1 {
			return ResolvedSession{}, &SessionSelectorError{Kind: "Ambiguous", Selector: selector, Matches: ids(hits)}
		}
		if len(hits) == 1 {
			return resolvedFor(hits[0], cwd), nil
		}
	}
	suggest := closestID(selector, local, all)
	return ResolvedSession{}, &SessionSelectorError{Kind: "NotFound", Selector: selector, SuggestedID: suggest}
}
func ids(h []SessionHeaderInfo) []string {
	r := make([]string, len(h))
	for i, x := range h {
		r[i] = x.ID
	}
	return r
}
func resolvedFor(h SessionHeaderInfo, cwd string) ResolvedSession {
	if sameSessionCWD(h, cwd) {
		return ResolvedSession{"Local", h.Path, ""}
	}
	return ResolvedSession{"Global", h.Path, h.CWD}
}
func closestID(selector string, local, all []SessionHeaderInfo) *string {
	norm := normalizeSessionID(selector)
	if len(norm) < 4 {
		return nil
	}
	set := map[string]bool{}
	for _, h := range append(append([]SessionHeaderInfo{}, local...), all...) {
		set[h.ID] = true
	}
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	best := int(^uint(0) >> 1)
	var candidate string
	tied := false
	for _, id := range ids {
		x := []rune(normalizeSessionID(id))
		y := []rune(norm)
		n := len(x)
		if len(y) < n {
			n = len(y)
		}
		d := editDistanceRunes(y, x[:n])
		if z := editDistanceRunes(y, x[len(x)-n:]); z < d {
			d = z
		}
		if d < best {
			best = d
			candidate = id
			tied = false
		} else if d == best {
			tied = true
		}
	}
	limit := len([]rune(norm)) / 5
	if limit < 1 {
		limit = 1
	}
	if tied || best > limit {
		return nil
	}
	return &candidate
}
func editDistanceRunes(a, b []rune) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i, x := range a {
		diag := row[0]
		row[0] = i + 1
		for j, y := range b {
			above := row[j+1]
			cost := 0
			if x != y {
				cost = 1
			}
			v := row[j+1] + 1
			if row[j]+1 < v {
				v = row[j] + 1
			}
			if diag+cost < v {
				v = diag + cost
			}
			row[j+1] = v
			diag = above
		}
	}
	return row[len(b)]
}
