package core

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

type HarnessDigestContext struct {
	GlobalDir            string
	LocalDir             *string
	Group                *GroupLookup
	IncludeIPython       bool
	IncludeShellExamples bool
	IncludeRefine        bool
}

type HarnessDigestRender struct {
	Digest           string
	StateFingerprint string
}

type HarnessDigestInputs struct {
	Context HarnessDigestContext
	Terms   HarnessQueryTerms
}

type LatestContextDigest struct {
	Timestamp        int64
	Digest           string
	StateFingerprint *string
}

func DigestQueryTerms(goalObjective *string, recentTextsNewestFirst []string) HarnessQueryTerms {
	terms := HarnessQueryTerms{}
	add := func(text string, weight float64) {
		for _, raw := range HarnessQueryTermsFromText(text) {
			if len(terms) >= 48 {
				if _, exists := terms[raw]; !exists {
					return
				}
			}
			if _, exists := terms[raw]; !exists {
				terms[raw] = weight
			}
		}
	}
	if goalObjective != nil {
		add(*goalObjective, 3)
	}
	weight := 2.0
	for i, text := range recentTextsNewestFirst {
		if i >= 4 {
			break
		}
		add(text, weight)
		weight -= 0.5
		if weight < 1 {
			weight = 1
		}
	}
	return terms
}

func HarnessDigestText(context *HarnessDigestContext, terms HarnessQueryTerms) string {
	return renderDigestWithFingerprint(context, terms).Digest
}

func renderDigestWithFingerprint(context *HarnessDigestContext, terms HarnessQueryTerms) HarnessDigestRender {
	global := LoadHarnessState(context.GlobalDir, HarnessScopeGlobal)
	var local *HarnessState
	if context.LocalDir != nil {
		state := LoadHarnessState(*context.LocalDir, HarnessScopeLocal)
		local = &state
	}
	var groupState *HarnessState
	groupName := ""
	if context.Group != nil {
		if group, ok := context.Group.Resolve(); ok {
			state := LoadHarnessState(group.Dir, HarnessScopeGroup)
			groupState = &state
			groupName = group.Name
		}
	}
	merged := MergeHarnessStates(&global, groupState, local)
	ipython, shell := context.IncludeIPython, context.IncludeShellExamples
	refine := ipython && context.IncludeRefine
	options := HarnessStatePromptOptions{
		IncludeIPythonExamples: &ipython,
		IncludeShellExamples:   &shell,
		IncludeRefineExamples:  &refine,
		QueryTerms:             terms,
	}
	if groupName != "" {
		options.GroupName = &groupName
	}
	digest := FormatHarnessStateForPrompt(&merged, options)
	return HarnessDigestRender{Digest: digest, StateFingerprint: HarnessDigestFingerprint(&merged, HarnessDigestRenderFlags{ipython, shell, refine})}
}

func (i *HarnessDigestInputs) Render() string {
	return i.RenderWithFingerprint().Digest
}

func (i *HarnessDigestInputs) RenderWithFingerprint() HarnessDigestRender {
	return renderDigestWithFingerprint(&i.Context, i.Terms)
}

func HarnessDigestMessageText(digest string) string {
	return HARNESS_DIGEST_PREFIX + digest + HARNESS_DIGEST_SUFFIX
}

func HarnessDigestPromptRow(digest string, timestamp uint64, stateFingerprint string) agent.AgentMessage {
	details, _ := json.Marshal(map[string]string{"digest": digest, "stateFingerprint": stateFingerprint})
	custom := CustomMessage{
		CustomType: HARNESS_DIGEST_CUSTOM_TYPE,
		Content:    types.UserContent{Text: HarnessDigestMessageText(digest)},
		Display:    false,
		Details:    details,
		Timestamp:  timestamp,
		Rest:       types.NewOrderedObject(),
	}
	content, _ := json.Marshal(custom)
	var detailsValue any
	_ = json.Unmarshal(details, &detailsValue)
	return agent.AgentMessage{
		Role:      "custom",
		Content:   content,
		Timestamp: int64(timestamp),
		Payload: map[string]any{
			"customType": custom.CustomType,
			"details":    detailsValue,
		},
	}
}

func PersistDigest(session *SessionManager, digest, stateFingerprint string) (string, error) {
	details, err := json.Marshal(map[string]string{"digest": digest, "stateFingerprint": stateFingerprint})
	if err != nil {
		return "", err
	}
	return session.AppendCustomMessage(HARNESS_DIGEST_CUSTOM_TYPE, types.UserContent{Text: HarnessDigestMessageText(digest)}, false, details)
}

func digestFromFrame(text string) (string, bool) {
	start := strings.Index(text, HARNESS_DIGEST_PREFIX)
	if start < 0 {
		return "", false
	}
	body := text[start+len(HARNESS_DIGEST_PREFIX):]
	end := strings.Index(body, HARNESS_DIGEST_SUFFIX)
	if end < 0 {
		return "", false
	}
	return strings.TrimRight(body[:end], "\n"), true
}

func LatestContextDigestDetails(messages []agent.AgentMessage) *LatestContextDigest {
	var latest *LatestContextDigest
	consider := func(timestamp int64, digest string, fingerprint *string) {
		if latest == nil || timestamp >= latest.Timestamp {
			latest = &LatestContextDigest{Timestamp: timestamp, Digest: digest, StateFingerprint: fingerprint}
		}
	}
	for _, message := range messages {
		switch message.RoleName() {
		case "user":
			if message.User == nil {
				continue
			}
			if digest, ok := digestFromFrame(loopUserText(message.User.Content)); ok {
				timestamp := message.User.Timestamp
				if timestamp == 0 {
					timestamp = message.Timestamp
				}
				consider(timestamp, digest, nil)
			}
		case "custom":
			if customType(message) != HARNESS_DIGEST_CUSTOM_TYPE {
				continue
			}
			var custom CustomMessage
			if json.Unmarshal(message.Content, &custom) != nil {
				continue
			}
			var details struct {
				Digest           string  `json:"digest"`
				StateFingerprint *string `json:"stateFingerprint"`
			}
			if json.Unmarshal(custom.Details, &details) != nil || details.Digest == "" {
				continue
			}
			timestamp := message.Timestamp
			if timestamp == 0 {
				timestamp = int64(custom.Timestamp)
			}
			consider(timestamp, details.Digest, details.StateFingerprint)
		}
	}
	return latest
}

func latestTypedDigestDetails(messages []types.AgentMessage) *LatestContextDigest {
	var latest *LatestContextDigest
	consider := func(timestamp int64, digest string, fingerprint *string) {
		if latest == nil || timestamp >= latest.Timestamp {
			latest = &LatestContextDigest{Timestamp: timestamp, Digest: digest, StateFingerprint: fingerprint}
		}
	}
	for _, message := range messages {
		var fields struct {
			Role                    string          `json:"role"`
			CustomType              string          `json:"customType"`
			Details                 json.RawMessage `json:"details"`
			Timestamp               int64           `json:"timestamp"`
			HarnessDigest           *string         `json:"harnessDigest"`
			HarnessStateFingerprint *string         `json:"harnessStateFingerprint"`
		}
		if json.Unmarshal(message.Raw, &fields) != nil {
			continue
		}
		if fields.Role == "" {
			fields.Role = message.Role
		}
		switch fields.Role {
		case "custom":
			if fields.CustomType != HARNESS_DIGEST_CUSTOM_TYPE {
				continue
			}
			var details struct {
				Digest           string  `json:"digest"`
				StateFingerprint *string `json:"stateFingerprint"`
			}
			if json.Unmarshal(fields.Details, &details) != nil || details.Digest == "" {
				continue
			}
			consider(fields.Timestamp, details.Digest, details.StateFingerprint)
		case "compactionSummary":
			if fields.HarnessDigest != nil && *fields.HarnessDigest != "" {
				consider(fields.Timestamp, *fields.HarnessDigest, fields.HarnessStateFingerprint)
			}
		}
	}
	return latest
}

func SessionArtifactDirForLog(log string) *string {
	base := filepath.Base(log)
	parent := filepath.Dir(log)
	trimmed := strings.TrimRight(log, string(filepath.Separator))
	if log != "" && base != "." && base != ".." && !strings.ContainsRune(trimmed, filepath.Separator) {
		home, ok := types.AgentDir()
		if !ok {
			return nil
		}
		return SessionArtifactDirForHome(home, log)
	}
	if log == "" || base == "." || base == ".." || base == string(filepath.Separator) || (parent != "." && filepath.Dir(parent) == parent) {
		return nil
	}
	ext := filepath.Ext(base)
	if ext == base {
		ext = ""
	}
	id := strings.TrimSuffix(base, ext)
	path := filepath.Join(filepath.Dir(parent), "session-artifacts", id)
	return &path
}

// SessionArtifactDirForHome resolves a stored session's artifact directory within home.
func SessionArtifactDirForHome(home, ref string) *string {
	id := SessionIDFromRef(ref)
	if id == "" || id == "." || id == ".." || strings.ContainsRune(id, filepath.Separator) {
		return nil
	}
	store, err := TranscriptsForHome(home)
	if err != nil {
		return nil
	}
	ancestry := []string{id}
	seen := map[string]bool{id: true}
	for {
		var parent *string
		err := store.Database().QueryRow(`SELECT parent_id FROM sessions WHERE id = ?`, id).Scan(&parent)
		if err != nil || parent == nil || *parent == "" {
			break
		}
		id = *parent
		if seen[id] {
			return nil
		}
		seen[id] = true
		ancestry = append(ancestry, id)
	}
	path := filepath.Join(home, "session-artifacts", ancestry[len(ancestry)-1])
	for i := len(ancestry) - 2; i >= 0; i-- {
		matches, err := filepath.Glob(filepath.Join(path, "*", ancestry[i]))
		if err != nil || len(matches) != 1 {
			return nil
		}
		path = matches[0]
	}
	return &path
}

func LocalHarnessDirForLog(log string) *string {
	artifact := SessionArtifactDirForLog(log)
	if artifact == nil {
		return nil
	}
	path := filepath.Join(*artifact, HARNESS_STATE_DIR_NAME)
	return &path
}

func (s *AgentSession) EnsureHarnessDigestContext() error {
	if s.Agent == nil {
		return errors.New("agent is unavailable")
	}
	if len(s.Agent.State().Messages) == 0 {
		s.DigestPending.Store(true)
		return nil
	}
	return s.appendStaleHarnessDigest()
}

func (s *AgentSession) RearmDigestPending() {
	s.DigestPending.Store(true)
}

func (s *AgentSession) PendingDigestPromptRow() (*agent.AgentMessage, error) {
	if !s.HarnessRefinementsEnabled() || !s.DigestPending.Swap(false) {
		return nil, nil
	}
	render, stale := s.freshDigest()
	if !stale {
		return nil, nil
	}
	row := HarnessDigestPromptRow(render.Digest, NowMillis(), render.StateFingerprint)
	return &row, nil
}

func (s *AgentSession) freshDigest() (HarnessDigestRender, bool) {
	inputs := s.harnessDigestInputs()
	if inputs == nil || s.Agent == nil {
		return HarnessDigestRender{}, false
	}
	fresh := inputs.RenderWithFingerprint()
	latest := LatestContextDigestDetails(s.Agent.State().Messages)
	if latest != nil && latest.StateFingerprint == nil {
		s.sessionMu.Lock()
		if s.Session != nil {
			if typed := latestTypedDigestDetails(s.Session.ActiveContext().Messages); typed != nil && typed.Digest == latest.Digest {
				latest.StateFingerprint = typed.StateFingerprint
			}
		}
		s.sessionMu.Unlock()
	}
	if latest == nil {
		return fresh, true
	}
	if latest.StateFingerprint != nil {
		return fresh, *latest.StateFingerprint != fresh.StateFingerprint
	}
	return fresh, latest.Digest != fresh.Digest
}

func (s *AgentSession) appendStaleHarnessDigest() error {
	render, stale := s.freshDigest()
	if !stale {
		return nil
	}
	message := HarnessDigestPromptRow(render.Digest, NowMillis(), render.StateFingerprint)
	s.Agent.AppendMessages([]agent.AgentMessage{message})
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if s.Session == nil {
		return errors.New("session is unavailable")
	}
	_, err := PersistDigest(s.Session, render.Digest, render.StateFingerprint)
	return err
}

func loopUserText(content any) string {
	if text, ok := content.(string); ok {
		return text
	}
	parts, ok := content.([]any)
	if !ok {
		if typed, valid := content.([]agent.UserPart); valid {
			var texts []string
			for _, part := range typed {
				if part.Type == "text" && part.Text != nil {
					texts = append(texts, part.Text.Text)
				}
			}
			return strings.Join(texts, " ")
		}
		return ""
	}
	var texts []string
	for _, part := range parts {
		value, ok := part.(map[string]any)
		if !ok || value["type"] != "text" {
			continue
		}
		switch text := value["text"].(type) {
		case string:
			texts = append(texts, text)
		case map[string]any:
			if nested, ok := text["text"].(string); ok {
				texts = append(texts, nested)
			}
		}
	}
	return strings.Join(texts, " ")
}
