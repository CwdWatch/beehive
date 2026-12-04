package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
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
	sessionID := filepath.Base(child)
	sessionID = sessionID[:len(sessionID)-len(filepath.Ext(sessionID))]
	cwd := filepath.Dir(child)
	summary, _ := json.Marshal(map[string]any{
		"id": sessionID, "lifecycle": "live", "activity": "idle", "isSessionActive": false,
		"runtimeKind": "subagent", "rlmDepth": edge.Depth, "sessionId": sessionID,
		"sessionFile": edge.Child, "sessionName": edge.Name, "cwd": cwd,
		"isStreaming": false, "isCompacting": false, "attachedClients": 0,
		"messageCount": 0, "parentSessionPath": edge.Parent, "rlmChildId": edge.ChildID,
	})
	agentID := sessionID
	if edge.ChildID != "" {
		parent := edge.Parent
		if parent != "" {
			agentID = filepath.Clean(parent) + "#" + edge.ChildID
		} else {
			agentID = edge.ChildID
		}
	}
	return agentID, summary, child
}

// HydrateSeededRosterSummary fills durable display fields after the edge-only row is visible.
// It returns false when the source transcript cannot be read; in that case callers retain the
// dirname fallback and may retry hydration later.
func HydrateSeededRosterSummary(summary json.RawMessage, file string) (json.RawMessage, bool) {
	info, ok := ReadSessionInfo(file)
	if !ok {
		return summary, false
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(summary, &object) != nil || object == nil {
		return summary, false
	}
	put := func(key string, value any) {
		encoded, err := json.Marshal(value)
		if err == nil {
			object[key] = encoded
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
	ledger, err := s.rlmSpawnLedgerFor(ctx)
	if err != nil {
		return nil
	}
	edges, _, err := ledger.Read()
	if err != nil {
		s.logLine("Could not seed the agent roster from the spawn ledger: " + err.Error())
		return nil
	}
	root = canonicalSessionPath(root)
	roots := s.RosterSeedRoots(ctx)
	if _, ok := roots[root]; !ok {
		return nil
	}
	parentByChild := make(map[string]string, len(edges))
	for _, edge := range edges {
		parentByChild[canonicalSessionPath(edge.Child)] = canonicalSessionPath(edge.Parent)
	}
	changed := make([]AgentRosterEntry, 0)
	retry := make([]AgentRosterEntry, 0)
	for _, edge := range edges {
		if edge.Deleted || !FamilyDescendsFrom(parentByChild, canonicalSessionPath(edge.Parent), map[string]struct{}{root: {}}) {
			continue
		}
		candidate := RlmLedgerEdge{ChildID: edge.ChildID, Parent: edge.Parent, Child: edge.Child, Depth: edge.Depth, Name: edge.Name}
		_, summary, file := SeededRosterSummary(candidate)
		s.rosterMu.Lock()
		existing := s.roster.GetBySessionFile(file)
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
	// Residency is checked again after the ledger read; a stopped root must not receive ghost rows.
	roots = s.RosterSeedRoots(ctx)
	if _, ok := roots[root]; !ok {
		return nil
	}
	s.PushSeededRows(changed)
	return append(changed, retry...)
}

// SpawnSeededHydration serializes reads to bound disk pressure and publishes a single batch.
func (s *Supervisor) SpawnSeededHydration(ctx context.Context, rows []AgentRosterEntry) {
	go func() {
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
			same := current != nil && current.Equal(row)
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
			if current != nil && current.Equal(row) {
				changed = append(changed, s.roster.WriteSeeded(summary, false))
			}
			s.rosterMu.Unlock()
		}
		s.PushSeededRows(changed)
	}()
}

// PushSeededRows ships rows only while they remain current, using replay semantics.
func (s *Supervisor) PushSeededRows(rows []AgentRosterEntry) {
	s.rosterMu.Lock()
	current := make([]AgentRosterEntry, 0, len(rows))
	for _, row := range rows {
		if got := s.roster.Get(row.AgentID); got != nil && got.Equal(row) {
			current = append(current, row)
		}
	}
	s.rosterMu.Unlock()
	s.PushRosterUpdateUnguarded(current, nil)
}

// SeedRosterLedger seeds all live ledger descendants of current resident roots. It writes
// edge-only entries first, then starts serial transcript hydration outside the roster lock.
func (s *Supervisor) SeedRosterLedger(ctx context.Context) {
	roots := s.RosterSeedRoots(ctx)
	if len(roots) == 0 {
		return
	}
	ledger, err := s.rlmSpawnLedgerFor(ctx)
	if err != nil {
		return
	}
	all, _, err := ledger.Read()
	if err != nil {
		s.logLine("Could not seed the agent roster from the spawn ledger: " + err.Error())
		return
	}
	parentByChild := make(map[string]string, len(all))
	for _, edge := range all {
		parentByChild[filepath.Clean(edge.Child)] = filepath.Clean(edge.Parent)
	}
	roots = s.RosterSeedRoots(ctx)
	changed := make([]AgentRosterEntry, 0)
	retry := make([]AgentRosterEntry, 0)
	for _, edge := range all {
		if edge.Deleted || !FamilyDescendsFrom(parentByChild, filepath.Clean(edge.Parent), roots) {
			continue
		}
		agentID, summary, file := SeededRosterSummary(RlmLedgerEdge{ChildID: edge.ChildID, Parent: edge.Parent, Child: edge.Child, Depth: edge.Depth, Name: edge.Name})
		s.rosterMu.Lock()
		existing := s.roster.Get(agentID)
		if existing == nil {
			existing = s.roster.GetBySessionFile(file)
		}
		if existing != nil {
			if existing.SeededCwd != nil && *existing.SeededCwd {
				retry = append(retry, *existing)
			}
			s.rosterMu.Unlock()
			continue
		}
		row := s.roster.WriteSeeded(summary, true)
		s.rosterMu.Unlock()
		changed = append(changed, row)
	}
	s.PushSeededRows(changed)
	if len(retry) > 0 {
		s.SpawnSeededHydration(ctx, retry)
	}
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
	}))
	s.pendingRegistrationSeedsMu.Unlock()
}
