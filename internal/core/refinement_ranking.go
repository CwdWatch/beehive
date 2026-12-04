package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type HarnessQueryTerms map[string]float64

func isRefinementCJK(r rune) bool {
	return r >= 0x3400 && r <= 0x9fff || r >= 0xf900 && r <= 0xfaff || r >= 0x3040 && r <= 0x30ff || r >= 0xac00 && r <= 0xd7af
}
func HarnessQueryTermsFromText(text string) []string {
	var out []string
	seen := map[string]bool{}
	runes := []rune(strings.ToLower(text))
	var run []rune
	flush := func() {
		if len(run) >= 3 {
			s := string(run)
			if !seen[s] {
				out = append(out, s)
				seen[s] = true
			}
		}
		run = nil
	}
	for i, r := range runes {
		if isRefinementCJK(r) {
			flush()
			if i+1 < len(runes) && isRefinementCJK(runes[i+1]) {
				s := string([]rune{r, runes[i+1]})
				if !seen[s] {
					out = append(out, s)
					seen[s] = true
				}
			}
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) {
			run = append(run, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}
func HarnessQueryTermIDF(entries []HarnessEntry, terms HarnessQueryTerms) map[string]float64 {
	out := map[string]float64{}
	for term := range terms {
		n := 0
		for _, e := range entries {
			if strings.Contains(strings.ToLower(e.Title+" "+e.Content+" "+e.ID+" "+e.Path), term) {
				n++
			}
		}
		if n > 0 {
			out[term] = math.Log(1 + float64(len(entries))/float64(n))
		}
	}
	return out
}
func ScoreHarnessEntryForQuery(e HarnessEntry, terms HarnessQueryTerms, idf map[string]float64) float64 {
	score := 0.0
	fields := []string{strings.ToLower(e.Title), strings.ToLower(e.Content), strings.ToLower(e.ID + " " + e.Path)}
	for term, w := range terms {
		m := 0
		for _, f := range fields {
			if strings.Contains(f, term) {
				m++
			}
		}
		factor := 1.0
		if idf != nil {
			factor = idf[term]
		}
		score += w * factor * (1 + float64(m)/2)
	}
	return score
}

type HarnessStatePromptOptions struct {
	MaxEntriesPerKind      *int
	MaxRefinements         *int
	MaxContentLength       *int
	QueryTerms             HarnessQueryTerms
	IncludeIPythonExamples *bool
	IncludeShellExamples   *bool
	IncludeRefineExamples  *bool
}

func FormatHarnessStateForPrompt(s *HarnessState, o HarnessStatePromptOptions) string {
	limit, cap := 3, 140
	if o.MaxEntriesPerKind != nil {
		limit = *o.MaxEntriesPerKind
	}
	if o.MaxContentLength != nil {
		cap = *o.MaxContentLength
	}
	var b strings.Builder
	b.WriteString("# Continual Harness State\n")
	for _, name := range REFINEMENT_KINDS {
		k := RefinementKind(name)
		rows := make([]HarnessEntry, 0, len(s.Entries[k]))
		for _, e := range s.Entries[k] {
			rows = append(rows, e)
		}
		sort.Slice(rows, func(i, j int) bool {
			return ScoreHarnessEntryForQuery(rows[i], o.QueryTerms, nil) > ScoreHarnessEntryForQuery(rows[j], o.QueryTerms, nil)
		})
		fmt.Fprintf(&b, "%s: %d\n", name, len(rows))
		n := limit
		if n > len(rows) {
			n = len(rows)
		}
		for _, e := range rows[:n] {
			scope := "global"
			if e.Scope != nil {
				scope = string(*e.Scope)
			}
			content := strings.Join(strings.Fields(e.Content), " ")
			rr := []rune(content)
			if len(rr) > cap {
				content = string(rr[:cap]) + "…"
			}
			fmt.Fprintf(&b, "- [%s:%s] %s (%s, v%d): %s\n", scope, e.ID, e.Title, e.Path, e.Version, content)
		}
		if len(rows) > n {
			fmt.Fprintf(&b, "- +%d more %s entries\n", len(rows)-n, name)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

const HARNESS_DIGEST_FINGERPRINT_VERSION uint32 = 1

type HarnessDigestRenderFlags struct {
	IncludeIPythonExamples bool
	IncludeShellExamples   bool
	IncludeRefineExamples  bool
}

func HarnessDigestFingerprint(s *HarnessState, f HarnessDigestRenderFlags) string {
	raw, _ := json.Marshal(struct {
		V uint32
		S *HarnessState
		F HarnessDigestRenderFlags
	}{1, s, f})
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

var _ = strconv.Itoa
var _ = utf8.RuneCountInString
