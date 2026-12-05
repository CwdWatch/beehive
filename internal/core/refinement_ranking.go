package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
)

const (
	DEFAULT_OVERVIEW_ENTRY_LIMIT              = 3
	DEFAULT_OVERVIEW_REFINEMENT_LIMIT         = 10
	DEFAULT_OVERVIEW_CONTENT_LIMIT            = 140
	HARNESS_DIGEST_FINGERPRINT_VERSION uint32 = 1
)

type HarnessQueryTerms map[string]float64

func isRefinementCJK(r rune) bool {
	return r >= 0x3040 && r <= 0x30ff ||
		r >= 0x3400 && r <= 0x4dbf ||
		r >= 0x4e00 && r <= 0x9fff ||
		r >= 0xf900 && r <= 0xfaff ||
		r >= 0xac00 && r <= 0xd7af ||
		r >= 0x20000 && r <= 0x2a6df ||
		r >= 0x2a700 && r <= 0x2b73f ||
		r >= 0x2b740 && r <= 0x2b81f ||
		r >= 0x2b820 && r <= 0x2ceaf ||
		r >= 0x2ceb0 && r <= 0x2ebef ||
		r >= 0x2ebf0 && r <= 0x2ee5f ||
		r >= 0x2f800 && r <= 0x2fa1f ||
		r >= 0x30000 && r <= 0x3134f ||
		r >= 0x31350 && r <= 0x323af ||
		r >= 0x323b0 && r <= 0x3347f
}

func HarnessQueryTermsFromText(text string) []string {
	terms := make([]string, 0)
	seen := make(map[string]bool)
	add := func(term string) {
		if !seen[term] {
			seen[term] = true
			terms = append(terms, term)
		}
	}
	pushSegment := func(segment []rune, cjk bool) {
		if len(segment) == 0 {
			return
		}
		if cjk {
			if len(segment) == 1 {
				add(string(segment))
				return
			}
			for i := 0; i+1 < len(segment); i++ {
				add(string(segment[i : i+2]))
			}
		} else if len(segment) >= 4 {
			add(string(segment))
		}
	}
	var run []rune
	flush := func() {
		if len(run) == 0 {
			return
		}
		segment := []rune{run[0]}
		segmentCJK := isRefinementCJK(run[0])
		for _, char := range run[1:] {
			cjk := isRefinementCJK(char)
			if cjk == segmentCJK {
				segment = append(segment, char)
				continue
			}
			pushSegment(segment, segmentCJK)
			segment = []rune{char}
			segmentCJK = cjk
		}
		pushSegment(segment, segmentCJK)
		run = nil
	}
	for _, char := range strings.ToLower(text) {
		if unicode.IsLetter(char) || unicode.IsNumber(char) {
			run = append(run, char)
		} else {
			flush()
		}
	}
	flush()
	return terms
}

func HarnessQueryTermIDF(entries []HarnessEntry, terms HarnessQueryTerms) map[string]float64 {
	idf := make(map[string]float64)
	if len(terms) == 0 {
		return idf
	}
	matches := make(map[string]int)
	for _, entry := range entries {
		title := strings.ToLower(entry.Title)
		content := strings.ToLower(entry.Content)
		identifier := strings.ToLower(entry.Path + " " + entry.ID)
		for term := range terms {
			if strings.Contains(title, term) || strings.Contains(content, term) || strings.Contains(identifier, term) {
				matches[term]++
			}
		}
	}
	for term, count := range matches {
		idf[term] = math.Log(1 + float64(len(entries))/float64(count))
	}
	return idf
}

func ScoreHarnessEntryForQuery(entry HarnessEntry, terms HarnessQueryTerms, idf map[string]float64) float64 {
	if len(terms) == 0 {
		return 0
	}
	fields := []string{strings.ToLower(entry.Title), strings.ToLower(entry.Content), strings.ToLower(entry.Path + " " + entry.ID)}
	score := 0.0
	for term, weight := range terms {
		matches := 0
		for _, field := range fields {
			if strings.Contains(field, term) {
				matches++
			}
		}
		if matches == 0 {
			continue
		}
		factor := 1.0
		if idf != nil {
			if value, ok := idf[term]; ok {
				factor = value
			}
		}
		score += weight * factor * (1 + float64(matches-1)*0.5)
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
	GroupName              *string
}

func FormatHarnessStateForPrompt(state *HarnessState, options HarnessStatePromptOptions) string {
	maxEntries := DEFAULT_OVERVIEW_ENTRY_LIMIT
	if options.MaxEntriesPerKind != nil {
		maxEntries = *options.MaxEntriesPerKind
	}
	if maxEntries < 0 {
		maxEntries = 0
	}
	maxRefinements := DEFAULT_OVERVIEW_REFINEMENT_LIMIT
	if options.MaxRefinements != nil {
		maxRefinements = *options.MaxRefinements
	}
	if maxRefinements < 0 {
		maxRefinements = 0
	}
	maxContentLength := DEFAULT_OVERVIEW_CONTENT_LIMIT
	if options.MaxContentLength != nil {
		maxContentLength = *options.MaxContentLength
	}
	if maxContentLength < 0 {
		maxContentLength = 0
	}
	includeIPython := options.IncludeIPythonExamples == nil || *options.IncludeIPythonExamples
	includeRefine := includeIPython
	if options.IncludeRefineExamples != nil {
		includeRefine = *options.IncludeRefineExamples
	}
	includeShell := options.IncludeShellExamples != nil && *options.IncludeShellExamples
	lines := []string{
		"# Continual Harness State",
		"",
		"Local continual harness entries belong to this Beehive session. Global continual harness entries persist across Beehive sessions.",
		"The continual harness entries below are compact summaries, not full descriptions. Use them as routing/context hints; inspect or refine the underlying continual harness entry only when detail matters.",
		"Default to local continual harness refinement for current task progress, temporary blockers, and session coordination. Use global continual harness refinement only for stable cross-session lessons, durable user preferences, reusable skills/subagents, or explicitly project-qualified facts.",
		"Use these continual harness prompt notes, memories, skills, and subagent specs when they are relevant. The base system prompt is immutable; prompt entries below are supplemental notes only.",
		"",
	}
	if options.GroupName != nil {
		lines = append(lines[:3], append([]string{fmt.Sprintf("Group continual harness entries belong to this session's group %q and are shared by every session in it. Use group instead of global continual harness refinement for lessons specific to that group's work.", *options.GroupName)}, lines[3:]...)...)
	}
	if includeRefine {
		lines = append(lines, "When to call `await refine.run()`: after a repeated failure, a reusable tactic emerges, a repeated delegation role should become a subagent spec, a repeated procedure should become a skill, a durable fact/preference should become a memory, a narrow behavioral policy should become a prompt addendum, a user corrects behavior that should persist locally or globally, validation shows a continual harness entry is wrong, or a skill/subagent/memory/prompt note should be created, updated, deleted, or rolled back. Keep `await refine.run()` continual harness edits small and evidence-backed.")
	} else {
		lines = append(lines, "When to refine the continual harness: after a repeated failure, a reusable tactic emerges, a repeated delegation role should become a subagent spec, a repeated procedure should become a skill, a durable fact/preference should become a memory, a narrow behavioral policy should become a prompt addendum, a user corrects behavior that should persist locally or globally, validation shows a continual harness entry is wrong, or a skill/subagent/memory/prompt note should be created, updated, deleted, or rolled back. Keep continual harness edits small and evidence-backed.")
	}
	lines = append(lines, "")
	if includeIPython {
		lines = append(lines, "Call contract: read each installed Python skill's SKILL.md and call its documented module function in the Python REPL; do not assume a `.run` entrypoint. Use `<skill_import> ...` in shell when a CLI exists. Continual harness skill entries are Python REPL skills with an explicit Python `reference` and `arguments` contract. Spawn a continual harness subagent spec by composing a concise task prompt and calling `handle = await rlm.spawn('sub-task', name='worker')`; admission returns immediately with `rlm_child_id`, `name`, `session_dir`, and `model`, never the child's answer. Results arrive only through explicit `agent_message` replies or files; children reply with `await agent_message.send(message, receiver_role='parent')`. Use `await rlm.list_subagents()` to recover direct child handles and `await agent_message.send(..., receiver_role='child', receiver_name=handle.name)` for follow-ups. Do not invent wrappers such as `call_skill(...)`, `run_subagent(...)`, or named subagent registries.")
	} else if includeShell {
		lines = append(lines, "Call contract: use installed skills as shell commands when available (for example `<skill_import> ...`). Continual harness entries are routing/context hints only in sessions without the Python REPL; do not use Python `await`, `asyncio`, or `rlm` examples unless the prompt also documents a Python kernel.")
	} else {
		lines = append(lines, "Call contract: continual harness entries are routing/context hints only in sessions without the Python REPL or shell access; do not use Python `await`, `asyncio`, `rlm`, or shell skill commands unless the prompt also documents those interfaces.")
	}
	lines = append(lines, "")

	totalEntries := 0
	for _, kindName := range REFINEMENT_KINDS {
		kind := RefinementKind(kindName)
		entries := make([]HarnessEntry, 0, len(state.Entries[kind]))
		for _, entry := range state.Entries[kind] {
			entries = append(entries, entry)
		}
		var idf map[string]float64
		if len(options.QueryTerms) > 0 {
			idf = HarnessQueryTermIDF(entries, options.QueryTerms)
		}
		sort.Slice(entries, func(i, j int) bool {
			if len(options.QueryTerms) > 0 {
				left := ScoreHarnessEntryForQuery(entries[i], options.QueryTerms, idf)
				right := ScoreHarnessEntryForQuery(entries[j], options.QueryTerms, idf)
				if left != right {
					return left > right
				}
			}
			return entrySortKey(entries[i]) < entrySortKey(entries[j])
		})
		totalEntries += len(entries)
		if kindName == "subagent" && len(entries) > 0 && includeIPython {
			lines = append(lines, fmt.Sprintf("%s: %d (invoke a spec by turning it into a concise task prompt and spawning with `await rlm.spawn('<task>', name='<worker>')`; admission returns a child handle, never the answer)", kindName, len(entries)))
		} else if kindName == "factory" && len(entries) > 0 && includeIPython {
			lines = append(lines, fmt.Sprintf("%s: %d (state-machine workflow specs; run one with `await rlm.factory.run('<id>')`; watch with `await rlm.factory.status(run_id)`, stop with `await rlm.factory.stop(run_id)`, resume a paused run with `await rlm.factory.resume(run_id)`)", kindName, len(entries)))
		} else {
			lines = append(lines, fmt.Sprintf("%s: %d", kindName, len(entries)))
		}
		if len(options.QueryTerms) > 0 && len(entries) > maxEntries {
			lines = append(lines, "(entries ranked by relevance to the current task; see harness.search)")
		}
		limit := maxEntries
		if limit > len(entries) {
			limit = len(entries)
		}
		for _, entry := range entries[:limit] {
			arguments := ""
			if entry.Kind == RefinementKindSkill && len(entry.Arguments) > 0 {
				if encoded, err := json.Marshal(entry.Arguments); err == nil {
					arguments = " args=" + compactHarnessText(string(encoded), maxContentLength)
				}
			}
			reference := ""
			if entry.Kind == RefinementKindSkill && len(entry.Reference) > 0 {
				if encoded, err := json.Marshal(entry.Reference); err == nil {
					reference = " ref=" + compactHarnessText(string(encoded), maxContentLength)
				}
			}
			lines = append(lines, fmt.Sprintf("- [%s:%s] %s (%s, v%d)%s%s: %s", harnessScopeName(entry), entry.ID, entry.Title, entry.Path, entry.Version, reference, arguments, compactHarnessText(entry.Content, maxContentLength)))
		}
		if overflow := len(entries) - limit; overflow > 0 {
			lines = append(lines, fmt.Sprintf("- +%d more %s entries", overflow, kindName))
		}
		lines = append(lines, "")
	}
	if totalEntries == 0 {
		lines = append(lines, "No saved harness entries yet.", "")
	}
	lines = append(lines, fmt.Sprintf("recent refinements: %d", len(state.Refinements)))
	start := len(state.Refinements) - maxRefinements
	if start < 0 {
		start = 0
	}
	for _, event := range state.Refinements[start:] {
		changes := "no applied edits"
		if len(event.Changes) > 0 {
			changes = strings.Join(event.Changes, ", ")
		}
		outcome := ""
		if event.Outcome != "" {
			outcome = "; outcome: " + compactHarnessText(event.Outcome, maxContentLength)
		}
		lines = append(lines, fmt.Sprintf("- [%s] %s: %s%s", event.ID, compactHarnessText(event.Trigger, maxContentLength), changes, outcome))
	}
	if overflow := len(state.Refinements) - maxRefinements; overflow > 0 {
		lines = append(lines, fmt.Sprintf("- +%d older refinement events", overflow))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func compactHarnessText(text string, maxLength int) string {
	normalized := strings.Join(strings.Fields(text), " ")
	runes := []rune(normalized)
	if len(runes) <= maxLength {
		return normalized
	}
	keep := maxLength - 3
	if keep < 0 {
		keep = 0
	}
	return string(runes[:keep]) + "..."
}

func entrySortKey(entry HarnessEntry) string {
	return entry.Path + "\x00" + entry.Title + "\x00" + entry.ID
}

func harnessScopeName(entry HarnessEntry) string {
	if entry.Scope == nil {
		return "global"
	}
	return string(*entry.Scope)
}

type HarnessDigestRenderFlags struct {
	IncludeIPythonExamples bool
	IncludeShellExamples   bool
	IncludeRefineExamples  bool
}

func HarnessDigestFingerprint(state *HarnessState, flags HarnessDigestRenderFlags) string {
	entries := make([]map[string]any, 0)
	for kind, records := range state.Entries {
		for _, entry := range records {
			material := map[string]any{
				"scope": harnessScopeName(entry), "kind": string(kind), "id": entry.ID,
				"title": entry.Title, "path": entry.Path, "version": entry.Version, "content": entry.Content,
			}
			if entry.Kind == RefinementKindSkill {
				reference := entry.Reference
				if reference == nil {
					reference = map[string]any{}
				}
				arguments := entry.Arguments
				if arguments == nil {
					arguments = map[string]any{}
				}
				material["reference"] = reference
				material["arguments"] = arguments
			}
			entries = append(entries, material)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		left := entries[i]["scope"].(string) + "\x00" + entries[i]["kind"].(string) + "\x00" + entries[i]["id"].(string)
		right := entries[j]["scope"].(string) + "\x00" + entries[j]["kind"].(string) + "\x00" + entries[j]["id"].(string)
		return left < right
	})
	refinements := make([]map[string]any, 0, len(state.Refinements))
	for _, event := range state.Refinements {
		refinements = append(refinements, map[string]any{"id": event.ID, "trigger": event.Trigger, "changes": event.Changes, "outcome": event.Outcome})
	}
	effectiveShell := flags.IncludeShellExamples
	if flags.IncludeIPythonExamples {
		effectiveShell = false
	}
	material := map[string]any{
		"version": HARNESS_DIGEST_FINGERPRINT_VERSION,
		"renderFlags": map[string]any{
			"includeIpythonExamples": flags.IncludeIPythonExamples,
			"includeShellExamples":   effectiveShell,
			"includeRefineExamples":  flags.IncludeRefineExamples,
		},
		"entries":     entries,
		"refinements": refinements,
	}
	var serialized strings.Builder
	encoder := json.NewEncoder(&serialized)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(material); err != nil {
		serialized.Reset()
	}
	payload := strings.TrimSuffix(serialized.String(), "\n")
	digest := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(digest[:])
}
