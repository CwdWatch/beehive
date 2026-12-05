package types

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type WorkerPidSighting struct {
	TimeMs   int64
	WorkerID string
}
type WorkerPidMap map[int64][]WorkerPidSighting

func WorkerIDFromSocketPath(path *string) *string { return workerIdFromSocket(path) }
func CollectWorkerPidMap(entries []IncidentLogEntry) WorkerPidMap {
	m := WorkerPidMap{}
	for _, e := range entries {
		w := workerIdFromSocket(e.SocketPath)
		if w == nil || e.Pid == nil {
			continue
		}
		m[*e.Pid] = append(m[*e.Pid], WorkerPidSighting{e.TimeMs, *w})
	}
	for k := range m {
		sort.SliceStable(m[k], func(i, j int) bool { return m[k][i].TimeMs < m[k][j].TimeMs })
	}
	return m
}
func workerForPid(m WorkerPidMap, pid *int64, at int64) *string {
	if pid == nil {
		return nil
	}
	var id *string
	for _, s := range m[*pid] {
		if s.TimeMs > at {
			break
		}
		x := s.WorkerID
		id = &x
	}
	return id
}
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
func errorMessage(s string) string {
	if strings.HasPrefix(s, "Error:") {
		return strings.TrimLeftFunc(s[len("Error:"):], unicode.IsSpace)
	}
	return s
}
func quotedTokens(s string) []string {
	out := []string{}
	for i := 0; i < len(s); i++ {
		if s[i] != '"' {
			continue
		}
		rest := s[i+1:]
		j := strings.IndexByte(rest, '"')
		if j < 0 {
			continue
		}
		name := rest[:j]
		if name != "" && !strings.Contains(name, "\n") {
			out = append(out, name)
		}
	}
	return out
}
func truncateText(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}
func incidentEvent(e IncidentLogEntry, sev IncidentSeverity, cat IncidentCategory, class, subject, summary string, tokens ...string) IncidentEvent {
	return IncidentEvent{e.TimeMs, sev, cat, class, subject, summary, tokens}
}
func daemonSubject(e IncidentLogEntry) string {
	if e.SocketPath != nil {
		return *e.SocketPath
	}
	return "daemon"
}

type commandFailure struct {
	severity   IncidentSeverity
	eventClass string
	summary    string
	tokens     []string
}

type workerStderrEvent struct {
	severity   IncidentSeverity
	eventClass string
	subject    string
	summary    string
	tokens     []string
}

func event(e IncidentLogEntry, sev IncidentSeverity, cat IncidentCategory, class, subject, summary string) IncidentEvent {
	return incidentEvent(e, sev, cat, class, subject, summary)
}

func classifyCommandFailure(command, errorText string) commandFailure {
	err := firstLine(errorText)
	if strings.Contains(err, "Timed out waiting for daemon worker response") {
		return commandFailure{severity: IncidentSeverityError, eventClass: "timeout", summary: fmt.Sprintf("command %s failed: timed out waiting for worker response", command)}
	}
	if incidentPatterns["authFailed"].MatchString(err) {
		return commandFailure{severity: IncidentSeverityError, eventClass: "auth", summary: fmt.Sprintf("command %s failed: worker authentication failed", command)}
	}
	if strings.Contains(err, "Session worker is starting") {
		return commandFailure{severity: IncidentSeverityWarn, eventClass: "command-failure", summary: fmt.Sprintf("command %s failed: session worker is starting", command)}
	}
	if strings.Contains(err, "preparing an update") {
		return commandFailure{severity: IncidentSeverityInfo, eventClass: "command-failure", summary: fmt.Sprintf("command %s failed: update restart in preparation", command)}
	}
	if strings.Contains(err, "Session worker is recovering") {
		return commandFailure{severity: IncidentSeverityWarn, eventClass: "command-failure", summary: fmt.Sprintf("command %s failed: session worker is recovering", command)}
	}
	if unknown := incidentPatterns["unknownSession"].FindStringSubmatch(err); len(unknown) > 1 {
		id := unknown[1]
		return commandFailure{severity: IncidentSeverityWarn, eventClass: "command-failure", summary: fmt.Sprintf("command %s failed: unknown active session %s", command, id), tokens: []string{id}}
	}
	return commandFailure{
		severity:   IncidentSeverityWarn,
		eventClass: "command-failure",
		summary:    fmt.Sprintf("command %s failed: %s", command, truncateText(errorMessage(firstLine(err)), 100)),
		tokens:     quotedTokens(err),
	}
}

func classifyWorkerStderrBody(id, body string, includeGeneric bool) *workerStderrEvent {
	tokens := []string{id}
	if strings.TrimSpace(body) == "" || incidentPatterns["stackFrame"].MatchString(body) {
		return nil
	}
	line := firstLine(body)
	subject := "worker " + id
	if incidentPatterns["workerListening"].MatchString(line) {
		return &workerStderrEvent{severity: IncidentSeverityInfo, eventClass: "worker-start", subject: subject, summary: "worker " + id + " started", tokens: tokens}
	}
	if incidentPatterns["crash"].MatchString(line) {
		return &workerStderrEvent{severity: IncidentSeverityCritical, eventClass: "worker-crash", subject: subject, summary: "worker " + id + " crashed: " + truncateText(line, 100), tokens: tokens}
	}
	if x := incidentPatterns["shutdownExit"].FindStringSubmatch(line); len(x) > 2 {
		return &workerStderrEvent{severity: IncidentSeverityInfo, eventClass: "worker-stop", subject: subject, summary: fmt.Sprintf("worker %s stopped (exit %s, %s session(s) closed)", id, x[1], x[2]), tokens: tokens}
	}
	if x := incidentPatterns["signalShutdown"].FindStringSubmatch(line); len(x) > 1 {
		return &workerStderrEvent{severity: IncidentSeverityInfo, eventClass: "worker-stop", subject: subject, summary: fmt.Sprintf("worker %s received %s; shutting down", id, x[1]), tokens: tokens}
	}
	if x := incidentPatterns["stopRequested"].FindStringSubmatch(line); len(x) > 1 {
		return &workerStderrEvent{severity: IncidentSeverityInfo, eventClass: "worker-stop", subject: subject, summary: fmt.Sprintf("worker %s stop requested (%s active session(s))", id, x[1]), tokens: tokens}
	}
	if x := incidentPatterns["passivated"].FindStringSubmatch(line); len(x) > 3 {
		passivatedTokens := []string{id, x[1]}
		name := strings.Trim(x[2], `"`)
		if name != "" {
			passivatedTokens = append(passivatedTokens, name)
		}
		return &workerStderrEvent{severity: IncidentSeverityInfo, eventClass: "worker-passivation", subject: "session " + x[1], summary: fmt.Sprintf("passivated idle child session %s (idle %sm)", x[1], x[3]), tokens: passivatedTokens}
	}
	if !includeGeneric {
		return nil
	}
	return &workerStderrEvent{severity: IncidentSeverityWarn, eventClass: "worker-stderr", subject: subject, summary: "worker " + id + " stderr: " + truncateText(line, 100), tokens: tokens}
}

func providerFailureEvent(e IncidentLogEntry, pids WorkerPidMap) IncidentEvent {
	workerID := workerForPid(pids, e.Pid, e.TimeMs)
	subject := "provider"
	var tokens []string
	if workerID != nil {
		subject = "worker " + *workerID
		tokens = []string{*workerID}
	} else if e.Pid != nil {
		subject = fmt.Sprintf("pid %d", *e.Pid)
	}
	if e.Msg != "provider stream failure" {
		return event(e, IncidentSeverityError, IncidentCategoryAnomaly, "provider", subject, truncateText(firstLine(e.Msg), 120))
	}
	kind := "unknown"
	if raw, ok := e.Fields.Values["kind"]; ok {
		var value *string
		if json.Unmarshal(raw, &value) == nil && value != nil {
			kind = *value
		}
	}
	status := ""
	if raw, ok := e.Fields.Values["status"]; ok {
		var value *int64
		if json.Unmarshal(raw, &value) == nil && value != nil {
			status = fmt.Sprintf(" %d", *value)
		}
	}
	return IncidentEvent{TimeMs: e.TimeMs, Severity: IncidentSeverityError, Category: IncidentCategoryAnomaly, EventClass: "provider", Subject: subject, Summary: fmt.Sprintf("provider stream failure (%s%s) for %s", kind, status, subject), Tokens: tokens}
}

func ClassifyIncidentEntry(e IncidentLogEntry, pids WorkerPidMap) *IncidentEvent {
	m := firstLine(e.Msg)
	wid := workerIdFromSocket(e.SocketPath)
	if e.Component == "ai.provider" {
		return ptrEvent(providerFailureEvent(e, pids))
	}
	if x := incidentPatterns["stderrForward"].FindStringSubmatch(e.Msg); len(x) > 0 {
		if body := classifyWorkerStderrBody(x[1], x[2], true); body != nil {
			return ptrEvent(incidentEvent(e, body.severity, IncidentCategorySupervisor, body.eventClass, body.subject, body.summary, body.tokens...))
		}
	}
	if incidentPatterns["supervisorListening"].MatchString(m) {
		return ptrEvent(incidentEvent(e, IncidentSeverityInfo, IncidentCategorySupervisor, "supervisor-start", daemonSubject(e), "daemon supervisor listening"))
	}
	if x := incidentPatterns["startupFailed"].FindStringSubmatch(m); len(x) > 1 {
		if strings.Contains(strings.ToLower(x[1]), "lock file is already being held") {
			return ptrEvent(incidentEvent(e, IncidentSeverityWarn, IncidentCategorySupervisor, "supervisor-start", daemonSubject(e), "supervisor startup blocked: another daemon holds the lock"))
		}
		return ptrEvent(incidentEvent(e, IncidentSeverityError, IncidentCategorySupervisor, "supervisor-start", daemonSubject(e), "supervisor startup failed: "+truncateText(errorMessage(firstLine(x[1])), 100)))
	}
	if x := incidentPatterns["supervisorCommand"].FindStringSubmatch(m); len(x) > 2 {
		classified := classifyCommandFailure(x[1], x[2])
		return ptrEvent(incidentEvent(e, classified.severity, IncidentCategorySupervisor, classified.eventClass, daemonSubject(e), classified.summary, classified.tokens...))
	}
	if x := incidentPatterns["daemonCommand"].FindStringSubmatch(m); len(x) > 2 {
		classified := classifyCommandFailure(x[1], x[2])
		subject := "worker"
		tokens := classified.tokens
		if wid != nil {
			subject = "worker " + *wid
			tokens = append([]string{*wid}, tokens...)
		}
		return ptrEvent(incidentEvent(e, classified.severity, IncidentCategorySupervisor, classified.eventClass, subject, classified.summary, tokens...))
	}
	if x := incidentPatterns["catchUp"].FindStringSubmatch(m); len(x) > 0 {
		sev := IncidentSeverityWarn
		cl := "command-failure"
		if strings.Contains(x[2], "Timed out waiting for daemon worker response") {
			sev = IncidentSeverityError
			cl = "timeout"
		}
		subject := daemonSubject(e)
		var tok []string
		if x[1] != "" {
			subject = "session " + x[1]
			tok = append(tok, x[1])
		}
		summary := "client catch-up failed"
		if x[1] != "" {
			summary += " for session " + x[1]
		}
		summary += ": " + truncateText(errorMessage(firstLine(x[2])), 100)
		return ptrEvent(incidentEvent(e, sev, IncidentCategorySupervisor, cl, subject, summary, tok...))
	}
	if x := incidentPatterns["heartbeat"].FindStringSubmatch(m); len(x) > 1 {
		sev, cl := IncidentSeverityWarn, "command-failure"
		if strings.Contains(x[1], "Timed out waiting for daemon worker response") {
			sev, cl = IncidentSeverityError, "timeout"
		}
		return ptrEvent(incidentEvent(e, sev, IncidentCategorySupervisor, cl, daemonSubject(e), "worker heartbeat list failed: "+truncateText(errorMessage(firstLine(x[1])), 100)))
	}
	recovery := []struct {
		pat, class string
		sev        IncidentSeverity
		cat        IncidentCategory
		verb       string
	}{{"recovered", "recovery-replay", IncidentSeverityWarn, IncidentCategoryRecovery, "recovered"}, {"recoveredPlain", "recovery-replay", IncidentSeverityInfo, IncidentCategoryRecovery, "recovered"}, {"adoptFailed", "recovery-failure", IncidentSeverityWarn, IncidentCategoryRecovery, "could not adopt"}, {"recoverFailed", "recovery-failure", IncidentSeverityError, IncidentCategoryRecovery, "could not recover"}, {"failedRetries", "recovery-failure", IncidentSeverityError, IncidentCategoryRecovery, "failed after three recovery attempts"}, {"unresponsive", "recovery-failure", IncidentSeverityError, IncidentCategoryRecovery, "is unresponsive"}, {"reclaimed", "recovery-action", IncidentSeverityInfo, IncidentCategoryRecovery, "reclaimed stale registration for stopped"}}
	for _, r := range recovery {
		if x := incidentPatterns[r.pat].FindStringSubmatch(m); len(x) > 1 {
			w := x[1]
			summary := fmt.Sprintf("worker %s %s", w, r.verb)
			if r.pat == "recovered" {
				count, breakdown := recoveryBreakdown(x[2])
				summary = fmt.Sprintf("worker %s recovered; %d uncertain operation%s not replayed (%s)", w, count, func() string {
					if count == 1 {
						return ""
					}
					return "s"
				}(), breakdown)
			} else if r.pat == "adoptFailed" || r.pat == "recoverFailed" {
				summary = fmt.Sprintf("%s worker %s: %s", r.verb, w, truncateText(errorMessage(firstLine(x[2])), 100))
			} else if r.pat == "unresponsive" {
				summary = m
			} else if r.pat == "reclaimed" {
				summary = "reclaimed stale registration for stopped worker " + w
			}
			return ptrEvent(incidentEvent(e, r.sev, r.cat, r.class, "worker "+w, summary, w))
		}
	}
	if x := incidentPatterns["migrated"].FindStringSubmatch(m); len(x) > 1 {
		return ptrEvent(incidentEvent(e, IncidentSeverityInfo, IncidentCategoryRecovery, "recovery-action", daemonSubject(e), "migrated "+x[1]+" scheduled jobs into session artifacts"))
	}
	if incidentPatterns["replacement"].MatchString(m) {
		return ptrEvent(incidentEvent(e, IncidentSeverityInfo, IncidentCategoryRecovery, "recovery-action", daemonSubject(e), m))
	}
	if incidentPatterns["woke"].MatchString(m) {
		return ptrEvent(incidentEvent(e, IncidentSeverityInfo, IncidentCategorySupervisor, "supervisor-action", daemonSubject(e), m))
	}
	if x := incidentPatterns["evictedIdle"].FindStringSubmatch(m); len(x) > 3 {
		return ptrEvent(incidentEvent(e, IncidentSeverityInfo, IncidentCategorySupervisor, "worker-stop", "worker "+x[1], fmt.Sprintf("evicted idle worker %s (idle %sm, %s session(s))", x[1], x[2], x[3]), x[1]))
	}
	if x := incidentPatterns["evictedEmpty"].FindStringSubmatch(m); len(x) > 1 {
		return ptrEvent(incidentEvent(e, IncidentSeverityInfo, IncidentCategorySupervisor, "worker-stop", "worker "+x[1], "evicted empty session worker "+x[1]+" on last detach", x[1]))
	}
	if e.Component == "coding-agent.daemon" && wid != nil {
		if body := classifyWorkerStderrBody(*wid, m, false); body != nil {
			return ptrEvent(incidentEvent(e, body.severity, IncidentCategorySupervisor, body.eventClass, body.subject, body.summary, body.tokens...))
		}
	}
	if e.Component == "coding-agent.daemon" || e.Component == "coding-agent.daemon-supervisor" {
		if wid == nil && incidentPatterns["crashPrefix"].MatchString(m) {
			return ptrEvent(incidentEvent(e, IncidentSeverityCritical, IncidentCategorySupervisor, "worker-crash", "worker", "worker crashed: "+truncateText(m, 100)))
		}
		sev := IncidentSeverityWarn
		if e.Level == "error" {
			sev = IncidentSeverityError
		}
		sub := daemonSubject(e)
		if wid != nil {
			sub = "worker " + *wid
		}
		return ptrEvent(incidentEvent(e, sev, IncidentCategorySupervisor, "diagnostic", sub, truncateText(m, 120)))
	}
	return nil
}
func ptrEvent(e IncidentEvent) *IncidentEvent { return &e }
func CollectIncidentEvents(entries []IncidentLogEntry, pids WorkerPidMap) []IncidentEvent {
	out := []IncidentEvent{}
	type seenLifecycle struct {
		event     IncidentEvent
		component string
	}
	last := map[string]seenLifecycle{}
	for _, e := range entries {
		v := ClassifyIncidentEntry(e, pids)
		if v == nil {
			continue
		}
		if v.EventClass == "worker-start" || v.EventClass == "worker-stop" || v.EventClass == "worker-crash" || v.EventClass == "worker-passivation" {
			k := v.Category.AsStr() + "|" + v.Summary
			if prev, ok := last[k]; ok && prev.component != e.Component && prev.event.TimeMs-v.TimeMs <= 2000 && prev.event.TimeMs-v.TimeMs >= -2000 {
				continue
			}
			last[k] = seenLifecycle{event: *v, component: e.Component}
		}
		out = append(out, *v)
	}
	return out
}
func incidentSummaryTime(ms int64) string { return time.UnixMilli(ms).Format(time.RFC3339) }
func parseIncidentStatus(s string) int64  { n, _ := strconv.ParseInt(s, 10, 64); return n }

func recoveryBreakdown(raw string) (int, string) {
	names := []string{}
	counts := map[string]int{}
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := counts[s]; !ok {
			names = append(names, s)
		}
		counts[s]++
	}
	if len(names) == 0 {
		return 0, "none listed"
	}
	sort.Slice(names, func(i, j int) bool {
		if counts[names[i]] == counts[names[j]] {
			return names[i] < names[j]
		}
		return counts[names[i]] > counts[names[j]]
	})
	limit := min(4, len(names))
	shown := 0
	parts := []string{}
	for _, name := range names[:limit] {
		shown += counts[name]
		parts = append(parts, fmt.Sprintf("%s x%d", name, counts[name]))
	}
	if len(names) > limit {
		parts = append(parts, fmt.Sprintf("+%d more", len(rawOps(raw))-shown))
	}
	return len(rawOps(raw)), strings.Join(parts, ", ")
}
func rawOps(raw string) []string {
	out := []string{}
	for _, s := range strings.Split(raw, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
