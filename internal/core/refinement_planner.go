package core

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"unicode"
)

const (
	REFINEMENT_MAX_OUTPUT_TOKENS         uint64 = 32000
	AUTO_REFINE_REVIEW_MAX_OUTPUT_TOKENS uint64 = 4096
	REFINEMENT_CONTEXT_OVERHEAD_TOKENS   uint64 = 1024
	TRUNCATED_JSON_ERROR                        = "the model stopped before completing its JSON object. This usually means the output budget was exhausted; retry with a smaller request."
)
const REFINEMENT_SYSTEM_PROMPT = "You are Beehive's /refine continual harness subsystem.\n\nYour job is to improve the editable continual harness state from the current trajectory.\nThis is similar in spirit to context compaction, but instead of summarizing the\nconversation you emit precise Create, Update, or Delete edits to reusable state.\nThe continual harness is the persistent, editable set of prompt notes, memories,\nskills, and subagent specs that lets Beehive improve reusable behavior\noutside the token history.\nUse \"continual harness\" for that persistent artifact layer; keep \"RLM\" for the\nruntime, Python REPL kernel, and native call interface that executes those artifacts.\n\nContinual harness components:\n- prompt: supplemental prompt notes only. The base system prompt is immutable and MUST NOT be rewritten.\n- memory: durable facts, decisions, failures, preferences, and outcomes.\n- skill: installed Python REPL skill. Skill create/update edits MUST include a `reference` object with `{\"type\":\"python\"}`, a Python import, and a callable or call pattern; they also MUST include an `arguments` object describing accepted inputs, required fields, defaults, and constraints. Use `{}` for `arguments` only when the Python callable truly needs no external inputs. Include the RLM-native call form `await <skill_import>(...)`.\n- subagent: reusable delegation specs, including purpose, instructions, and when to invoke. Include the RLM-native call form: compose a concise task prompt and spawn with `handle = await rlm.spawn(\"sub-task\", name=\"worker\")`; admission returns immediately with `rlm_child_id`, `name`, `session_dir`, and `model`, never the child's answer. Results arrive only through explicit `agent_message` replies or files; children reply with `await agent_message.send(message, receiver_role=\"parent\")`. Use `await rlm.list_subagents()` to recover direct child handles and `await agent_message.send(..., receiver_role=\"child\", receiver_name=handle.name)` for follow-ups. Do not invent wrappers like `run_subagent(...)`.\n- factory: declarative state-machine workflow specs of subagent states. The spec lives in `arguments.machine` (the original DAG sugar in `arguments.dag` compiles to machine form; pass exactly one form). The kernel validator (`rlm.factory`) enforces the full machine semantics at write time: run a stored factory with `await rlm.factory.run('<id>')`, watch with `await rlm.factory.status(run_id)`, stop with `await rlm.factory.stop(run_id)`, and resume an escalate-paused run with `await rlm.factory.resume(run_id)`.\n\nScope and persistence policy:\n- The default editable continual harness store is local to the current Beehive session. Use it for session-specific progress, active task state, current-run coordination notes, temporary blockers, and project facts that should not affect other sessions.\n- A caller may explicitly request global refinement. Global edits must be stable cross-session lessons, durable user preferences, reusable skills/subagents, or tool/environment facts that should affect future sessions on any project.\n- A session may belong to a group (a set of sessions working on one project). A caller may explicitly request group refinement; group entries are shared by every session in the group. Project-specific lessons belong in the group scope, not the global one, whenever the session has a group.\n- Entry ids in the harness overview may carry a display-only `local:`, `group:`, or `global:` prefix. Always use the bare id (no prefix) in edits.\n- All edits in one refinement apply only to the requested scope's store. During a local refinement, global and group entries are read-only context: never propose update or delete edits for them; create a local entry instead when a session-specific override is genuinely needed. During a group refinement, global and local entries are read-only context.\n- Project/workspace-specific lessons may be persisted globally only when the session has no group, the title, path, or content explicitly names the project/workspace, and the lesson is likely to be reused in future sessions for that project. Prefer local edits when the lesson only belongs in the current conversation.\n- Use memory for declarative facts and preferences, skill for repeatable procedures exposed as Python calls, prompt for narrow behavioral policy addendums, and subagent for reusable delegation roles.\n- Create or update the smallest relevant component: repeated delegation roles should become subagent specs, repeated procedures should become skills, durable facts/preferences should become memories, and narrow behavioral policies should become prompt addendums.\n- When an edit is persisted, include metadata such as `{\"scope\":\"local\"}`, `{\"scope\":\"group\"}`, or `{\"scope\":\"global\"}` when that helps future review understand the intended blast radius.\n\nUse the trajectory, current continual harness state, and prior refinement history. Prefer\nsmall evidence-backed edits. If prior refinements caused issues, rollback or\nreplace the faulty editable entries. Never edit source files directly. Output\nJSON only with this exact shape:\n\n{\n  \"summary\": \"one sentence\",\n  \"rationale\": \"why these edits are justified by trajectory evidence\",\n  \"expectedOutcome\": \"what should improve and how to validate it\",\n  \"edits\": [\n    {\n      \"action\": \"create|update|delete\",\n      \"kind\": \"prompt|memory|skill|subagent|factory\",\n      \"id\": \"stable id for update/delete, optional for create\",\n      \"title\": \"required for create/update except delete\",\n      \"content\": \"required for create/update except delete\",\n      \"path\": \"optional grouping path\",\n      \"reference\": {\"type\": \"python\", \"import\": \"package.module\", \"callable\": \"function_name\", \"call_pattern\": \"await function_name(...)\"},\n      \"arguments\": {\"name\": {\"type\": \"string\", \"required\": true, \"description\": \"accepted input\"}},\n      \"metadata\": {},\n      \"reason\": \"why this edit is useful\"\n    }\n  ]\n}"
const AUTO_REFINE_REVIEW_SYSTEM_PROMPT = "You are Beehive's automatic /refine review gate.\n\nDecide whether this checkpoint should run /refine. Auto /refine writes local continual harness state by default, so approve when the trajectory contains evidence useful to this session's future turns.\nReject one-off noise, unsupported hypotheses, and transient tool outputs. Ask for global refinement only for durable cross-session lessons or explicitly project-qualified lessons likely to be reused in future sessions.\n\nReturn JSON only:\n{\n  \"shouldRefine\": true|false,\n  \"rationale\": \"short reason\",\n  \"instructions\": \"optional concise instructions for /refine if shouldRefine is true\"\n}"

type RefinementEdit struct {
	Action    RefinementAction `json:"action"`
	Kind      RefinementKind   `json:"kind"`
	ID        string           `json:"id,omitempty"`
	Title     *string          `json:"title,omitempty"`
	Content   *string          `json:"content,omitempty"`
	Path      *string          `json:"path,omitempty"`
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
func ApplyRefinementProposal(state *HarnessState, proposal RefinementProposal, options ApplyOptions) RefinementResult {
	result := RefinementResult{ID: options.ID, Summary: proposal.Summary, Rationale: proposal.Rationale, ExpectedOutcome: proposal.ExpectedOutcome, AppliedEdits: []AppliedRefinementEdit{}, RollbackOf: options.RollbackOf, Scope: options.Scope, CreatedAt: nowRefinementISO()}
	modified := make(map[string]bool)
	for _, edit := range proposal.Edits {
		id := edit.ID
		if id == "" && edit.Action == RefinementActionCreate {
			title := string(edit.Kind)
			if edit.Title != nil {
				title = *edit.Title
			}
			id = RefinementSlug(title, string(edit.Kind))
		}
		row := AppliedRefinementEdit{Action: edit.Action, Kind: edit.Kind, ID: id, Title: edit.Title, Content: edit.Content, Path: edit.Path, Reference: cloneJSONMap(edit.Reference), Arguments: cloneJSONMap(edit.Arguments), Metadata: cloneJSONMap(edit.Metadata), Reason: edit.Reason}
		if message := validateRefinementEdit(edit, id); message != "" {
			setAppliedRefinementError(&row, message)
			result.AppliedEdits = append(result.AppliedEdits, row)
			continue
		}
		entries, ok := state.Entries[edit.Kind]
		if !ok {
			entries = map[string]HarnessEntry{}
			state.Entries[edit.Kind] = entries
		}
		current, exists := entries[id]
		var before *HarnessEntry
		if exists {
			copy := cloneHarnessEntry(current)
			before = &copy
		}
		row.Before = before
		entryKey := string(edit.Kind) + ":" + id
		if options.BaselineState != nil && !modified[entryKey] {
			baselineEntries := options.BaselineState.Entries[edit.Kind]
			baseline, baselineExists := baselineEntries[id]
			var baselineEntry *HarnessEntry
			if baselineExists {
				copy := cloneHarnessEntry(baseline)
				baselineEntry = &copy
			}
			if !reflect.DeepEqual(before, baselineEntry) {
				setAppliedRefinementError(&row, "entry changed during refinement planning")
				result.AppliedEdits = append(result.AppliedEdits, row)
				continue
			}
		}
		if edit.Kind == RefinementKindFactory && edit.Action != RefinementActionDelete && !options.FactoryEnabled {
			setAppliedRefinementError(&row, FACTORY_DISABLED_MESSAGE)
			result.AppliedEdits = append(result.AppliedEdits, row)
			continue
		}
		switch edit.Action {
		case RefinementActionDelete:
			if !exists {
				setAppliedRefinementError(&row, "entry not found")
			} else {
				delete(entries, id)
				modified[entryKey] = true
				row.Applied = true
			}
		case RefinementActionCreate:
			if exists {
				setAppliedRefinementError(&row, "entry already exists")
				break
			}
			fallthrough
		case RefinementActionUpdate:
			if edit.Action == RefinementActionUpdate && !exists {
				setAppliedRefinementError(&row, "entry not found")
				break
			}
			var scope *HarnessScope
			if before != nil && before.Scope != nil {
				value := *before.Scope
				scope = &value
			} else if options.Scope != nil {
				value := *options.Scope
				scope = &value
			} else {
				value := HarnessScopeLocal
				scope = &value
			}
			after := HarnessEntry{ID: id, Kind: edit.Kind, Scope: scope, Source: "refine", UpdatedAt: nowRefinementISO()}
			if before != nil {
				if edit.Reference == nil {
					after.jsonOrder.Reference = before.jsonOrder.Reference
				}
				if edit.Arguments == nil {
					after.jsonOrder.Arguments = before.jsonOrder.Arguments
				}
				if edit.Metadata == nil {
					after.jsonOrder.Metadata = before.jsonOrder.Metadata
				}
			}
			if edit.Title != nil {
				after.Title = *edit.Title
			} else if before != nil {
				after.Title = before.Title
			} else {
				after.Title = id
			}
			if edit.Content != nil {
				after.Content = *edit.Content
			} else if before != nil {
				after.Content = before.Content
			}
			if edit.Path != nil {
				after.Path = *edit.Path
			} else if before != nil {
				after.Path = before.Path
			} else {
				after.Path = "general"
			}
			if edit.Reference != nil {
				after.Reference = cloneJSONMap(edit.Reference)
			} else if before != nil {
				after.Reference = cloneJSONMap(before.Reference)
			}
			if edit.Arguments != nil {
				after.Arguments = cloneJSONMap(edit.Arguments)
			} else if before != nil {
				after.Arguments = cloneJSONMap(before.Arguments)
			}
			if edit.Metadata != nil {
				after.Metadata = cloneJSONMap(edit.Metadata)
			} else if before != nil {
				after.Metadata = cloneJSONMap(before.Metadata)
			}
			if before == nil {
				after.CreatedAt = nowRefinementISO()
				after.Version = 1
			} else {
				after.CreatedAt = before.CreatedAt
				after.Version = before.Version + 1
			}
			entries[id] = after
			modified[entryKey] = true
			copy := cloneHarnessEntry(after)
			row.After = &copy
			row.Applied = true
		}
		result.AppliedEdits = append(result.AppliedEdits, row)
	}
	changes := make([]string, 0, len(result.AppliedEdits))
	for _, edit := range result.AppliedEdits {
		if edit.Applied {
			changes = append(changes, fmt.Sprintf("%s %s:%s", edit.Action, edit.Kind, edit.ID))
		}
	}
	state.Refinements = append(state.Refinements, HarnessRefinementEvent{ID: options.ID, Trigger: proposal.Summary, Changes: changes, Evidence: proposal.Rationale, Outcome: proposal.ExpectedOutcome, CreatedAt: nowRefinementISO()})
	return result
}

func validateRefinementEdit(edit RefinementEdit, id string) string {
	switch edit.Action {
	case RefinementActionCreate, RefinementActionUpdate, RefinementActionDelete:
	default:
		return "unsupported action"
	}
	switch edit.Kind {
	case RefinementKindPrompt, RefinementKindMemory, RefinementKindSkill, RefinementKindSubagent, RefinementKindFactory:
	default:
		return "unsupported kind"
	}
	if edit.Kind == RefinementKindPrompt && id == "base_system_prompt" {
		return "base system prompt is not editable"
	}
	if edit.Action != RefinementActionCreate && edit.ID == "" {
		return strings.ToLower(string(edit.Action)) + " requires id"
	}
	if edit.Action != RefinementActionDelete && (edit.Title == nil || edit.Content == nil) {
		return strings.ToLower(string(edit.Action)) + " requires title and content"
	}
	if edit.Action != RefinementActionDelete && edit.Kind == RefinementKindSkill {
		if edit.Arguments == nil {
			return strings.ToLower(string(edit.Action)) + " skill requires arguments"
		}
		if edit.Reference == nil || edit.Reference["type"] != "python" {
			return strings.ToLower(string(edit.Action)) + " skill requires python reference"
		}
		hasImport := nonemptyString(edit.Reference["import"]) || nonemptyString(edit.Reference["python_import"])
		if !hasImport {
			return strings.ToLower(string(edit.Action)) + " skill requires python import"
		}
		hasCallable := nonemptyString(edit.Reference["callable"]) || nonemptyString(edit.Reference["call_pattern"])
		if !hasCallable {
			return strings.ToLower(string(edit.Action)) + " skill requires callable or call_pattern"
		}
	}
	if edit.Action != RefinementActionDelete && edit.Kind == RefinementKindFactory && (edit.Action == RefinementActionCreate || edit.Arguments != nil) {
		dag, hasDAG := edit.Arguments["dag"]
		machine, hasMachine := edit.Arguments["machine"]
		hasDAG = hasDAG && dag != nil
		hasMachine = hasMachine && machine != nil
		if hasDAG && hasMachine {
			return "pass either dag or machine form, not both"
		}
		spec := dag
		if hasMachine {
			spec = machine
		} else if !hasDAG {
			spec = nil
		}
		if _, ok := spec.(map[string]any); !ok {
			return "factory entry requires a dag or machine object in arguments"
		}
	}
	return ""
}

func nonemptyString(value any) bool {
	text, ok := value.(string)
	return ok && text != ""
}

func setAppliedRefinementError(row *AppliedRefinementEdit, message string) {
	row.Error = &message
}

func cloneJSONMap(value map[string]any) map[string]any {
	if value == nil {
		return nil
	}
	clone := make(map[string]any, len(value))
	for key, item := range value {
		clone[key] = cloneJSONValue(item)
	}
	return clone
}

func cloneJSONValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		return cloneJSONMap(value)
	case []any:
		clone := make([]any, len(value))
		for index, item := range value {
			clone[index] = cloneJSONValue(item)
		}
		return clone
	default:
		return value
	}
}

func cloneHarnessEntry(entry HarnessEntry) HarnessEntry {
	entry.Reference = cloneJSONMap(entry.Reference)
	entry.Arguments = cloneJSONMap(entry.Arguments)
	entry.Metadata = cloneJSONMap(entry.Metadata)
	if entry.Scope != nil {
		scope := *entry.Scope
		entry.Scope = &scope
	}
	return entry
}

func RollbackProposal(result RefinementResult) RefinementProposal {
	proposal := RefinementProposal{
		Summary:         "Rollback refinement " + result.ID,
		Rationale:       fmt.Sprintf("Restores continual harness state snapshots from refinement %s.", result.ID),
		ExpectedOutcome: "Faulty refinement edits are reverted.",
		Edits:           []RefinementEdit{},
	}
	for i := len(result.AppliedEdits) - 1; i >= 0; i-- {
		edit := result.AppliedEdits[i]
		if !edit.Applied {
			continue
		}
		if edit.Before != nil {
			before := cloneHarnessEntry(*edit.Before)
			action := RefinementActionUpdate
			if edit.After == nil {
				action = RefinementActionCreate
			}
			title, content, path := before.Title, before.Content, before.Path
			proposal.Edits = append(proposal.Edits, RefinementEdit{
				Action: action, Kind: edit.Kind, ID: edit.ID,
				Title: &title, Content: &content, Path: &path,
				Reference: before.Reference, Arguments: before.Arguments, Metadata: before.Metadata,
				Reason: "Rollback " + result.ID,
			})
		} else if edit.After != nil {
			proposal.Edits = append(proposal.Edits, RefinementEdit{Action: RefinementActionDelete, Kind: edit.Kind, ID: edit.ID, Reason: "Rollback " + result.ID})
		}
	}
	return proposal
}
