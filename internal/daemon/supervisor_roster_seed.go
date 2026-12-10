package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"

	"github.com/csmoke66/beehive/internal/types"
)

// FamilyDescendsFrom walks parent links from start to any root, stopping safely on cycles.
func FamilyDescendsFrom(parentByChild map[string]string, start string, roots map[string]struct{}) bool {
	visited := make(map[string]struct{})
	current := filepath.Clean(start)
	for {
		if _, seen := visited[current]; seen {
			return false
		}
		visited[current] = struct{}{}
		if _, root := roots[current]; root {
			return true
		}
		parent, ok := parentByChild[current]
		if !ok {
			return false
		}
		current = filepath.Clean(parent)
	}
}

// SeededRosterSummary builds the passive display row from a live ledger edge alone.
// Hydration is deliberately separate so a roster collision never opens the child transcript.
func SeededRosterSummary(edge RlmLedgerEdge) (string, json.RawMessage, string) {
	child := filepath.Clean(edge.Child)
	base := filepath.Base(child)
	sessionID := base
	if ext := filepath.Ext(base); ext != "" && ext != base {
		sessionID = base[:len(base)-len(ext)]
	}
	cwd := filepath.Dir(child)
	if cwd == "." {
		cwd = ""
	}
	summary := types.NewOrderedObject()
	put := func(key string, value any) { raw, _ := json.Marshal(value); summary.Set(key, raw) }
	put("id", sessionID)
	put("lifecycle", "live")
	put("activity", "idle")
	put("isSessionActive", false)
	put("runtimeKind", "subagent")
	put("rlmDepth", edge.Depth)
	put("sessionId", sessionID)
	put("sessionFile", edge.Child)
	put("sessionName", edge.Name)
	put("cwd", cwd)
	put("isStreaming", false)
	put("isCompacting", false)
	put("attachedClients", 0)
	put("messageCount", 0)
	put("parentSessionPath", edge.Parent)
	put("rlmChildId", edge.ChildID)
	encoded, _ := json.Marshal(summary)
	agentID := edge.ChildID
	if edge.Parent != "" {
		agentID = edge.Parent + "#" + edge.ChildID
	}
	return agentID, encoded, CanonicalSessionPath(edge.Child)
}

// HydrateSeededRosterSummary fills durable display fields after the edge-only row is visible.
// It returns false when the source transcript cannot be read; in that case callers retain the
// dirname fallback and may retry hydration later.
func HydrateSeededRosterSummary(summary json.RawMessage, file string) (json.RawMessage, bool) {
	info, ok := ReadSessionInfo(file)
	if !ok {
		return summary, false
	}
	var object types.JsonMap
	if json.Unmarshal(summary, &object) != nil || object.Values == nil {
		return summary, false
	}
	put := func(key string, value any) {
		encoded, err := json.Marshal(value)
		if err == nil {
			object.Set(key, encoded)
		}
	}
	put("cwd", info.Cwd)
	if info.Model != nil {
		put("model", map[string]string{"provider": info.Model[0], "modelId": info.Model[1]})
	}
	if info.ThinkingLevel != nil {
		put("thinkingLevel", *info.ThinkingLevel)
	}
	if info.Usage != nil {
		put("usage", info.Usage)
	}
	encoded, err := json.Marshal(object)
	return encoded, err == nil
}

// SeedRosterFamilyEdges writes passive descendants from ledger edges before any transcript reads.
func (s *Supervisor) SeedRosterFamilyEdges(ctx context.Context, root string) []AgentRosterEntry {
	ledger, err := s.rlmSpawnLedgerFor(nil)
	if err != nil {
		return nil
	}
	edges, _, err := ledger.Read()
	if err != nil {
		s.logLine("Could not seed the agent roster from the spawn ledger: " + err.Error())
		return nil
	}
	root = CanonicalSessionPath(root)
	roots := s.RosterSeedRoots(ctx)
	if _, ok := roots[root]; !ok {
		return nil
	}
	parentByChild := make(map[string]string, len(edges))
	for _, edge := range edges {
		if !edge.Deleted {
			parentByChild[CanonicalSessionPath(edge.Child)] = CanonicalSessionPath(edge.Parent)
		}
	}
	// Include the resident's siblings when its parent is not resident.
	familyRoot := root
	if parent, ok := parentByChild[root]; ok {
		familyRoot = parent
	}
	// Revalidate residency after the ledger read and before any roster writes.
	roots = s.RosterSeedRoots(ctx)
	if _, ok := roots[root]; !ok {
		return nil
	}
	changed := make([]AgentRosterEntry, 0)
	retry := make([]AgentRosterEntry, 0)
	live := ledger.liveEdges(edges)
	for _, edge := range edges {
		if edge.Deleted || !live[liveEdgeKey{edge.ChildID, CanonicalSessionPath(edge.Child)}] || !FamilyDescendsFrom(parentByChild, CanonicalSessionPath(edge.Parent), map[string]struct{}{familyRoot: {}}) {
			continue
		}
		candidate := RlmLedgerEdge{ChildID: edge.ChildID, Parent: edge.Parent, Child: edge.Child, Depth: edge.Depth, Name: edge.Name}
		agentID, summary, file := SeededRosterSummary(candidate)
		s.rosterMu.Lock()
		existing := s.roster.Get(agentID)
		if existing == nil {
			existing = s.roster.BySessionFile(file)
		}
		if existing != nil {
			if existing.SeededCwd != nil && *existing.SeededCwd {
				retry = append(retry, *existing)
			}
			s.rosterMu.Unlock()
			continue
		}
		changed = append(changed, s.roster.WriteSeeded(summary, true))
		s.rosterMu.Unlock()
	}
	s.PushSeededRows(changed)
	return append(changed, retry...)
}

// SpawnSeededHydration serializes reads to bound disk pressure and publishes a single batch.
func (s *Supervisor) SpawnSeededHydration(ctx context.Context, rows []AgentRosterEntry) {
	go func() { s.HydrateSeededRows(ctx, rows) }()
}

func seededRosterEntryUnchanged(current, snapshot AgentRosterEntry) bool {
	if !jsonValuesEqual(current.Summary, snapshot.Summary) || len(current.Rest) != len(snapshot.Rest) {
		return false
	}
	for key, value := range current.Rest {
		other, ok := snapshot.Rest[key]
		if !ok || !jsonValuesEqual(value, other) {
			return false
		}
	}
	current.Summary, snapshot.Summary = nil, nil
	current.Rest, snapshot.Rest = nil, nil
	return reflect.DeepEqual(current, snapshot)
}

// HydrateSeededRows serializes transcript reads and writes back only while the roster holds the pre-read row.
func (s *Supervisor) HydrateSeededRows(_ context.Context, rows []AgentRosterEntry) {
	changed := make([]AgentRosterEntry, 0)
	for _, row := range rows {
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(row.Summary, &fields)
		file := rawStringValue(fields["sessionFile"])
		if file == "" {
			continue
		}
		s.rosterMu.Lock()
		current := s.roster.Get(row.AgentID)
		same := current != nil && seededRosterEntryUnchanged(*current, row)
		s.rosterMu.Unlock()
		if !same {
			continue
		}
		summary, ok := HydrateSeededRosterSummary(row.Summary, file)
		if !ok {
			continue
		}
		s.rosterMu.Lock()
		current = s.roster.Get(row.AgentID)
		if current != nil && seededRosterEntryUnchanged(*current, row) {
			changed = append(changed, s.roster.WriteSeeded(summary, false))
		}
		s.rosterMu.Unlock()
	}
	s.PushSeededRows(changed)
}

// PushSeededRows ships rows only while they remain current, using replay semantics.
func (s *Supervisor) PushSeededRows(rows []AgentRosterEntry) {
	s.rosterMu.Lock()
	current := make([]AgentRosterEntry, 0, len(rows))
	for _, row := range rows {
		if got := s.roster.Get(row.AgentID); got != nil && seededRosterEntryUnchanged(*got, row) {
			current = append(current, row)
		}
	}
	s.rosterMu.Unlock()
	s.PushRosterUpdateUnguarded(current, nil)
}

// SeedRosterLedger hydrates live ledger descendants before publishing the boot snapshot rows.
func (s *Supervisor) SeedRosterLedger(ctx context.Context) {
	roots := s.RosterSeedRoots(ctx)
	if len(roots) == 0 {
		return
	}
	ledger, err := s.rlmSpawnLedgerFor(nil)
	if err != nil {
		return
	}
	edges, _, err := ledger.Read()
	if err != nil {
		s.logLine("Could not seed the agent roster from the spawn ledger: " + err.Error())
		return
	}
	parentByChild := make(map[string]string, len(edges))
	for _, edge := range edges {
		if !edge.Deleted {
			parentByChild[CanonicalSessionPath(edge.Child)] = CanonicalSessionPath(edge.Parent)
		}
	}
	roots = s.RosterSeedRoots(ctx)
	changed := make([]AgentRosterEntry, 0)
	retry := make([]AgentRosterEntry, 0)
	for _, edge := range edges {
		if edge.Deleted || !FamilyDescendsFrom(parentByChild, CanonicalSessionPath(edge.Parent), roots) {
			continue
		}
		candidate := RlmLedgerEdge{ChildID: edge.ChildID, Parent: edge.Parent, Child: edge.Child, Depth: edge.Depth, Name: edge.Name}
		agentID, summary, file := SeededRosterSummary(candidate)
		s.rosterMu.Lock()
		existing := s.roster.Get(agentID)
		if existing == nil {
			existing = s.roster.BySessionFile(file)
		}
		if existing != nil {
			if existing.SeededCwd != nil && *existing.SeededCwd {
				retry = append(retry, *existing)
			}
			s.rosterMu.Unlock()
			continue
		}
		s.rosterMu.Unlock()
		hydrated := false
		if next, ok := HydrateSeededRosterSummary(summary, file); ok {
			summary = next
			hydrated = true
		}
		rootsNow := s.RosterSeedRoots(ctx)
		if !ledger.EdgeIsLive(edge.ChildID, edge.Child) || !FamilyDescendsFrom(parentByChild, CanonicalSessionPath(edge.Parent), rootsNow) {
			continue
		}
		s.rosterMu.Lock()
		existing = s.roster.Get(agentID)
		if existing == nil {
			existing = s.roster.BySessionFile(file)
		}
		if existing != nil {
			s.rosterMu.Unlock()
			continue
		}
		row := s.roster.WriteSeeded(summary, !hydrated)
		s.rosterMu.Unlock()
		changed = append(changed, row)
	}
	s.PushSeededRows(changed)
	if len(retry) > 0 {
		s.SpawnSeededHydration(ctx, retry)
	}
	updates := s.RefreshDeletedDescendantUsage(ctx)
	s.PushRosterUpdate(updates, nil)
}

type supervisorTrackedTask struct {
	Done <-chan struct{}
}

func (s *Supervisor) spawnTracked(run func()) supervisorTrackedTask {
	done := make(chan struct{})
	go func() {
		defer close(done)
		run()
	}()
	return supervisorTrackedTask{Done: done}
}

// SpawnRosterBootSeed runs the one boot ledger seed after worker adoption has settled.
func (s *Supervisor) SpawnRosterBootSeed(ctx context.Context) {
	s.pendingRegistrationSeedsMu.Lock()
	s.pendingRegistrationSeeds = append(s.pendingRegistrationSeeds, s.spawnTracked(func() { s.SeedRosterLedger(ctx) }))
	s.pendingRegistrationSeedsMu.Unlock()
}

// SpawnRosterRegistrationSeed starts the family-only seed for one newly registered root.
func (s *Supervisor) SpawnRosterRegistrationSeed(ctx context.Context, root string) {
	s.pendingRegistrationSeedsMu.Lock()
	s.pendingRegistrationSeeds = append(s.pendingRegistrationSeeds, s.spawnTracked(func() {
		rows := s.SeedRosterFamilyEdges(ctx, root)
		if len(rows) > 0 {
			s.SpawnSeededHydration(ctx, rows)
		}
		go func() { s.PushRosterUpdate(s.RefreshDeletedDescendantUsage(ctx), nil) }()
	}))
	s.pendingRegistrationSeedsMu.Unlock()
}

type rosterUsageBucket struct {
	Ticket uint64
	Values map[string]SessionUsageSummary
}

// DeletedDescendantUsageBucket gives each independent ledger fold a roster ticket before
// reading. Late older folds cannot overwrite a newer completed fold.
func (s *Supervisor) DeletedDescendantUsageBucket(ctx context.Context) (rosterUsageBucket, bool) {
	s.rosterMu.Lock()
	ticket := s.roster.BeginBucketFold()
	s.rosterMu.Unlock()
	ledger, err := s.rlmSpawnLedgerFor(nil)
	if err == nil {
		var values map[string]SessionUsageSummary
		values, err = ledger.DeletedDescendantUsageByParent()
		if err == nil {
			return rosterUsageBucket{Ticket: ticket, Values: values}, true
		}
	}
	s.logLine("Could not refresh deleted-descendant usage: " + err.Error())
	return rosterUsageBucket{}, false
}

// RefreshDeletedDescendantUsage applies a successful bucket and returns rows for the caller's push.
func (s *Supervisor) RefreshDeletedDescendantUsage(ctx context.Context) []AgentRosterEntry {
	bucket, ok := s.DeletedDescendantUsageBucket(ctx)
	if !ok {
		return nil
	}
	s.rosterMu.Lock()
	changed := s.roster.SetDeletedDescendantUsage(bucket.Ticket, bucket.Values)
	s.rosterMu.Unlock()
	return changed
}

// SpawnRosterBootSeed runs the one boot ledger seed after worker adoption has settled.
