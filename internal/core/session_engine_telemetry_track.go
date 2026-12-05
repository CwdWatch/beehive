package core

// TelemetryEventSink accepts privacy-safe event names and scalar properties.
type TelemetryEventSink interface {
	Track(name string, properties map[string]any)
}

func trackProps(sink TelemetryEventSink, event string, props map[string]any) {
	if sink != nil {
		sink.Track(event, props)
	}
}

// TrackDaemonEventSummary records only the supervision window's event counts.
func TrackDaemonEventSummary(sink TelemetryEventSink, windowMS uint64, counts map[string]uint64, savedSessionsUsageRowsMax uint64) {
	properties := map[string]any{"kind": "summary", "window_ms": windowMS}
	for key, count := range counts {
		properties[key] = count
	}
	if _, ok := counts["saved_sessions_list_count"]; ok {
		properties["saved_sessions_usage_rows_max"] = savedSessionsUsageRowsMax
	}
	trackProps(sink, "daemon event", properties)
}

// TrackProviderStatusViewed reports aggregate status counts and whether the caller refreshed.
func TrackProviderStatusViewed(sink TelemetryEventSink, providers []ProviderStatus, policy ProviderStatusCachePolicy) {
	failed := 0
	for _, provider := range providers {
		if provider.State == StateExpired || provider.State == StateError {
			failed++
		}
	}
	trackProps(sink, "provider status viewed", map[string]any{
		"provider_count": len(providers),
		"error_count":    failed,
		"refresh":        policy == ProviderStatusRefetch,
	})
}

// TrackDeletedChildUsageCaptured records only source and count, never spend values.
func TrackDeletedChildUsageCaptured(sink TelemetryEventSink, source string, count int) {
	trackProps(sink, "daemon event", map[string]any{"kind": "deleted_child_usage_captured", "source": source, "count": count})
}

// TrackModelRefused reports provider/model categories without the refused selector.
func TrackModelRefused(sink TelemetryEventSink, surface, provider, model string) {
	trackProps(sink, "model refused", map[string]any{"surface": surface, "provider_category": ProviderCategory(&provider), "model_category": ModelCategory(model)})
}

// TrackPluginRouterUsed reports outcome and coarse model categories only.
func TrackPluginRouterUsed(sink TelemetryEventSink, provider, model *string) {
	p := map[string]any{"outcome": "failed"}
	if provider != nil && model != nil {
		p["outcome"] = "routed"
		p["provider_category"] = ProviderCategory(provider)
		p["model_category"] = ModelCategory(*model)
	}
	trackProps(sink, "plugin router used", p)
}

// TrackWorkerAdoption records aggregate outcomes, never session identities.
func TrackWorkerAdoption(sink TelemetryEventSink, adoptedLive, revived, skippedIdle, stopped, failed int) {
	trackProps(sink, "daemon event", map[string]any{"kind": "worker_adoption", "adopted_live": adoptedLive, "revived": revived, "skipped_idle": skippedIdle, "stopped": stopped, "failed": failed})
}

// TrackCompactionAbortDeclared records the supervisor's compaction-abort declaration.
func TrackCompactionAbortDeclared(sink TelemetryEventSink) {
	trackProps(sink, "daemon event", map[string]any{"kind": "compaction_abort_declared", "count": 1})
}

// TrackWorkerChildrenClosed reports the number of closed children.
func TrackWorkerChildrenClosed(sink TelemetryEventSink, count int) {
	trackProps(sink, "daemon event", map[string]any{"kind": "worker_children_closed", "count": count})
}
