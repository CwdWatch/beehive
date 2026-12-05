package types

import (
	"regexp"
	"strings"
)

var incidentTimestampPattern = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})(?:[T ](\d{2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?(Z|[+-]\d{2}:?\d{2})?)?$`)
var incidentPatterns = map[string]*regexp.Regexp{
	"workerSocket": regexp.MustCompile(`^(?:beehive-)?worker-[0-9a-f]+-([0-9a-f]{12})(?:\.sock)?$`), "stderrForward": regexp.MustCompile(`^Session worker ([0-9a-f]{12}) stderr: ?([\s\S]*)$`), "supervisorListening": regexp.MustCompile(`^Beehive daemon supervisor \S+ listening on \S+$`), "workerListening": regexp.MustCompile(`^Beehive daemon listening on \S+$`), "crash": regexp.MustCompile(`^(?:uncaught exception|unhandled rejection): (.+)$`), "crashPrefix": regexp.MustCompile(`^(?:uncaught exception|unhandled rejection): `), "shutdownExit": regexp.MustCompile(`^shutting down \(exit (\d+)\); closing (\d+) active session\(s\)$`), "signalShutdown": regexp.MustCompile(`^received (\S+); shutting down$`), "stopRequested": regexp.MustCompile(`^shutdown command received over socket; (\d+) active session\(s\) will be closed$`), "passivated": regexp.MustCompile(`^Passivated idle child sessionId=(\S+) name=("[^"]*"|\S+) idleMinutes=(\d+)$`), "startupFailed": regexp.MustCompile(`^Daemon supervisor startup failed: (.+)$`), "supervisorCommand": regexp.MustCompile(`^Supervisor command (\S+) failed: (.+)$`), "daemonCommand": regexp.MustCompile(`^daemon command "([^"]+)" failed: (.+)$`), "catchUp": regexp.MustCompile(`^(?:Failed|could not)(?: to)? catch up (?:snapshot )?client \S+(?: for (\S+))?: (.+)$`), "heartbeat": regexp.MustCompile(`^Could not list heartbeats from a worker: (.+)$`), "recovered": regexp.MustCompile(`^Recovered worker (\S+) without replaying uncertain operations: (.+)$`), "recoveredPlain": regexp.MustCompile(`^Recovered worker (\S+)$`), "adoptFailed": regexp.MustCompile(`^Could not adopt worker (\S+): (.+)$`), "recoverFailed": regexp.MustCompile(`^Could not recover worker (\S+): (.+)$`), "failedRetries": regexp.MustCompile(`^Worker (\S+) failed after three recovery attempts$`), "unresponsive": regexp.MustCompile(`^Worker (\S+) is unresponsive; parked failed after \d+ probe rounds$`), "reclaimed": regexp.MustCompile(`^Reclaimed stale registration for stopped worker (\S+)$`), "migrated": regexp.MustCompile(`^Migrated (\d+) scheduled jobs into session artifacts$`), "replacement": regexp.MustCompile(`^launched replacement supervisor on \S+$`), "woke": regexp.MustCompile(`^Woke session worker for a due scheduled job: \S+$`), "evictedIdle": regexp.MustCompile(`^Evicted idle worker (\S+) root=\S* idleMinutes=(\d+) sessions=(\d+)$`), "evictedEmpty": regexp.MustCompile(`^Evicted empty session worker (\S+) root=\S+ on last client detach$`), "unknownSession": regexp.MustCompile(`Unknown active session: (\S+)`), "stackFrame": regexp.MustCompile(`^\s*at\s`), "authFailed": regexp.MustCompile(`(?i)authentication failed`),
}

func workerIdFromSocket(path *string) *string {
	if path == nil {
		return nil
	}
	i := strings.LastIndexAny(*path, "/\\")
	name := (*path)[i+1:]
	m := incidentPatterns["workerSocket"].FindStringSubmatch(name)
	if len(m) < 2 {
		return nil
	}
	return &m[1]
}
