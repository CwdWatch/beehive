package daemon

import (
	"strconv"
	"strings"
)

const (
	MaxConsecutiveFailures uint32 = 5
	StableLifetimeMS       uint64 = 30_000
	BaseRestartBackoffMS   uint64 = 250
	MaxRestartBackoffMS    uint64 = 30_000
	RestartBackoffEnv             = "BEEHIVE_DAEMON_RESTART_BACKOFF_BASE_MS"
)

// NextFailureCount resets to one after a worker proves stable for the configured lifetime.
func NextFailureCount(current uint32, spawnedAtMS, nowMS uint64) uint32 {
	if spawnedAtMS > 0 && nowMS >= spawnedAtMS && nowMS-spawnedAtMS >= StableLifetimeMS {
		return 1
	}
	return current + 1
}

// RestartBackoffMS applies the capped exponential crash-loop delay.
func RestartBackoffMS(failures uint32, override string) uint64 {
	base := BaseRestartBackoffMS
	if n, err := strconv.ParseUint(strings.TrimSpace(override), 10, 64); err == nil && n > 0 {
		base = n
	}
	shift := failures
	if shift > 0 {
		shift--
	}
	if shift > 7 {
		shift = 7
	}
	if base > MaxRestartBackoffMS>>shift {
		return MaxRestartBackoffMS
	}
	delay := base << shift
	if delay > MaxRestartBackoffMS {
		return MaxRestartBackoffMS
	}
	return delay
}
