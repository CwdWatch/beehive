package core

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/csmoke66/beehive/internal/agent"
	telemetryclient "github.com/csmoke66/beehive/internal/telemetry"
	"github.com/csmoke66/beehive/internal/types"
)

const ExecutionModeUnknown = "unknown"

// RecordingSwitch is a session's live opt-out switch, asked at turn boundaries.
type RecordingSwitch struct{ Enabled func() bool }

// TelemetryWiring carries the shared client, execution mode, clock and opt-out switch.
type TelemetryWiring struct {
	Client           *telemetryclient.TelemetryClient
	ExecutionMode    *string
	Now              func() uint64
	TelemetryEnabled *RecordingSwitch
}

// SkillCounts are the skills present at session start.
type SkillCounts struct {
	SkillCount       int
	PythonSkillCount int
}

type counterValues struct {
	skillUseCount                 uint64
	backgroundWakePauseCount      uint64
	mcpConnectorUseCount          uint64
	groupHarnessEntryCreatedCount uint64
	kernelBootstrapCount          uint64
	kernelBootstrapColdCount      uint64
	kernelBootstrapFailedCount    uint64
	kernelBootstrapMaxMS          uint64
	rlmChildUsageCount            uint64
	rlmChildInputTokens           uint64
	rlmChildOutputTokens          uint64
	rlmChildCacheReadTokens       uint64
	rlmChildCacheWriteTokens      uint64
	rlmChildCost                  float64
	featureOutcomes               map[string]uint64
}

// SessionCounters are the per-session counters that ride `agent session ended`.
type SessionCounters struct {
	mu      sync.Mutex
	values  counterValues
	enabled func() bool
	once    sync.Once
}

// SetTelemetryEnabled installs the live opt-out switch; the first switch wins.
func (c *SessionCounters) SetTelemetryEnabled(enabled func() bool) {
	c.once.Do(func() { c.enabled = enabled })
}

func (c *SessionCounters) with(update func(*counterValues)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.enabled != nil && !c.enabled() {
		return
	}
	update(&c.values)
}

// NoteMCPConnectorUse counts one MCP connector call.
func (c *SessionCounters) NoteMCPConnectorUse() {
	c.with(func(v *counterValues) { v.mcpConnectorUseCount++ })
}

// NoteGroupHarnessEntriesCreated counts group-scope harness entries created.
func (c *SessionCounters) NoteGroupHarnessEntriesCreated(count uint64) {
	c.with(func(v *counterValues) { v.groupHarnessEntryCreatedCount += count })
}

// NoteKernelBootstrap counts one kernel boot.
func (c *SessionCounters) NoteKernelBootstrap(cold, succeeded bool, durationMS uint64) {
	c.with(func(v *counterValues) {
		v.kernelBootstrapCount++
		if cold {
			v.kernelBootstrapColdCount++
		}
		if !succeeded {
			v.kernelBootstrapFailedCount++
		}
		v.kernelBootstrapMaxMS = max(v.kernelBootstrapMaxMS, durationMS)
	})
}

func (c *SessionCounters) writeInto(properties telemetryclient.Properties) {
	c.with(func(v *counterValues) {
		for _, pair := range []struct {
			key   string
			value uint64
		}{
			{"skill_use_count", v.skillUseCount},
			{"background_wake_pause_count", v.backgroundWakePauseCount},
			{"mcp_connector_use_count", v.mcpConnectorUseCount},
			{"group_harness_entry_created_count", v.groupHarnessEntryCreatedCount},
			{"kernel_bootstrap_count", v.kernelBootstrapCount},
			{"kernel_bootstrap_cold_count", v.kernelBootstrapColdCount},
			{"kernel_bootstrap_failed_count", v.kernelBootstrapFailedCount},
			{"kernel_bootstrap_max_ms", v.kernelBootstrapMaxMS},
			{"rlm_child_usage_count", v.rlmChildUsageCount},
			{"rlm_child_input_tokens", v.rlmChildInputTokens},
			{"rlm_child_output_tokens", v.rlmChildOutputTokens},
			{"rlm_child_cache_read_tokens", v.rlmChildCacheReadTokens},
			{"rlm_child_cache_write_tokens", v.rlmChildCacheWriteTokens},
		} {
			properties.Set(pair.key, pair.value)
		}
		if v.rlmChildUsageCount > 0 {
			properties.Set("rlm_child_cost", v.rlmChildCost)
		}
		for key, count := range v.featureOutcomes {
			properties.Set(key, count)
		}
	})
}

type usageTotals struct {
	input, output, cacheRead, cacheWrite, totalTokens, modelCallCount uint64
}

func (u *usageTotals) add(usage agent.Usage) {
	u.input += usage.Input
	u.output += usage.Output
	u.cacheRead += usage.CacheRead
	u.cacheWrite += usage.CacheWrite
	u.totalTokens += usage.TotalTokens
	u.modelCallCount++
}

func (u *usageTotals) merge(other usageTotals) {
	u.input += other.input
	u.output += other.output
	u.cacheRead += other.cacheRead
	u.cacheWrite += other.cacheWrite
	u.totalTokens += other.totalTokens
	u.modelCallCount += other.modelCallCount
}

type sessionTotals struct {
	runCount, successfulRunCount, failedRunCount, abortedRunCount uint64
	promptCount, toolCallCount, videoAttachmentCount              uint64
	compactionCount, retryCount, failoverCount, modelErrorCount   uint64
	usage                                                         usageTotals
}

type toolCategoryStats struct {
	calls, failures, durationMS, maxDurationMS uint64
}

type activeRun struct {
	startedAt                uint64
	ended                    bool
	endedAt                  *uint64
	firstTurnStartedAt       *uint64
	firstModelEventMS        *uint64
	visibleTTFTMS            *uint64
	currentTurnStartedAt     *uint64
	modelLatencyMS           uint64
	maxModelLatencyMS        uint64
	turnCount                uint64
	toolCallCount            uint64
	toolErrorCount           uint64
	videoAttachmentCount     uint64
	compactionCount          uint64
	retryCount               uint64
	failoverCount            uint64
	usage                    usageTotals
	lastAssistant            *agent.AssistantMessage
	retryPending             bool
	runID                    string
	runIndex                 uint64
	triggerPending           bool
	trigger                  telemetryclient.RunTrigger
	firstReasoningMS         *uint64
	runToFirstTextMS         *uint64
	toolDurationMS           uint64
	retryWaitMS              uint64
	maxStreamGapMS           *uint64
	lastStreamEventAt        *uint64
	successfulModelCallCount uint64
	usageComplete            bool
	costUSD                  float64
	modelLatencies           []uint64
	modelErrorCount          uint64
	errorCategoryCounts      map[string]uint64
	compactionDurationMS     uint64
	toolSummary              map[telemetryclient.ToolCategory]*toolCategoryStats
}

type telemetryState struct {
	sessionID        string
	startedAt        uint64
	totals           sessionTotals
	activeRun        *activeRun
	toolStarts       map[string]uint64
	telemetryEnabled *RecordingSwitch
	recording        bool
	now              func() uint64
}

func (s *telemetryState) severOffPeriodRun() {
	s.activeRun = nil
	clear(s.toolStarts)
}

func (s *telemetryState) observeTurnBoundary() {
	s.recording = s.telemetryEnabled == nil || s.telemetryEnabled.Enabled()
	if !s.recording {
		s.severOffPeriodRun()
	}
}

// SessionTelemetry is the installed session telemetry: the subscription plus the state the
// agent events feed; it finalizes the session on End.
type SessionTelemetry struct {
	client        *telemetryclient.TelemetryClient
	mu            sync.Mutex
	state         *telemetryState
	executionMode string
	counters      *SessionCounters
	ended         atomic.Bool
	subscription  *agent.Subscription
}

func telemetryNowMillis() uint64 { return uint64(time.Now().UnixMilli()) }

// InstallSessionTelemetry subscribes the telemetry state machine to the agent and emits
// `agent started`.
func InstallSessionTelemetry(loop *agent.Agent, wiring *TelemetryWiring, skillCounts *SkillCounts, counters *SessionCounters) *SessionTelemetry {
	mode := ExecutionModeUnknown
	if wiring.ExecutionMode != nil {
		mode = *wiring.ExecutionMode
	}
	now := wiring.Now
	if now == nil {
		now = telemetryNowMillis
	}
	if counters == nil {
		counters = &SessionCounters{}
	}
	t := &SessionTelemetry{client: wiring.Client, executionMode: mode, counters: counters, state: &telemetryState{
		sessionID: uuid.NewString(), startedAt: now(), toolStarts: map[string]uint64{},
		telemetryEnabled: wiring.TelemetryEnabled, recording: true, now: now,
	}}
	t.subscription = loop.Subscribe(func(event agent.AgentEvent, _ agent.AbortSignal) error {
		t.handleEvent(event)
		return nil
	})
	properties := telemetryclient.BaseProperties(mode)
	properties.Set("session_id", t.state.sessionID)
	if skillCounts != nil {
		properties.Set("skill_count", uint64(skillCounts.SkillCount))
		properties.Set("python_skill_count", uint64(skillCounts.PythonSkillCount))
	}
	t.client.Track("agent started", properties)
	return t
}

func (t *SessionTelemetry) NoteGroupHarnessEntriesCreated(count uint64) {
	if t != nil {
		t.counters.NoteGroupHarnessEntriesCreated(count)
	}
}

func (t *SessionTelemetry) NotePromptSegmentEdit() {
	if t != nil {
		t.client.Track("session prompt segments changed", telemetryclient.NewProperties())
	}
}

// NoteCompaction counts a completed compaction into the active run.
func (t *SessionTelemetry) NoteCompaction(durationMS *uint64) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.state.recording {
		t.state.severOffPeriodRun()
		return
	}
	if run := t.state.activeRun; run != nil {
		run.compactionCount++
		if durationMS != nil {
			run.compactionDurationMS += *durationMS
		}
	}
}

// NoteBilledCall counts an out-of-loop model call's cost into the active run.
func (t *SessionTelemetry) NoteBilledCall(usage types.Usage) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.state.recording {
		t.state.severOffPeriodRun()
		return
	}
	if run := t.state.activeRun; run != nil {
		run.costUSD += float64(usage.Cost.Total)
	}
}

// NoteAutoRetryEvent folds one auto-retry start or end into the active run.
func (t *SessionTelemetry) NoteAutoRetryEvent(event AutoRetryEvent) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.state.recording {
		t.state.severOffPeriodRun()
		return
	}
	run := t.state.activeRun
	if run == nil {
		return
	}
	switch event.Kind {
	case "start":
		run.retryCount++
		run.retryWaitMS += event.DelayMS
		run.retryPending = true
		if event.Reason.BackupModel != "" {
			run.failoverCount++
		}
	case "end":
		run.retryPending = false
	}
}

// NoteFeatureOutcome counts `feature_<name>_<outcome>_count`.
func (t *SessionTelemetry) NoteFeatureOutcome(feature, outcome string) {
	key, ok := telemetryclient.FeatureOutcomeKey(feature, outcome)
	if t == nil || !ok {
		return
	}
	t.counters.with(func(v *counterValues) {
		if v.featureOutcomes == nil {
			v.featureOutcomes = map[string]uint64{}
		}
		v.featureOutcomes[key]++
	})
}

// NoteSkillUsed counts a /skill expansion.
func (t *SessionTelemetry) NoteSkillUsed() {
	if t != nil {
		t.counters.with(func(v *counterValues) { v.skillUseCount++ })
	}
}

// NoteBackgroundWakesPaused counts a background-wake pause.
func (t *SessionTelemetry) NoteBackgroundWakesPaused() {
	if t != nil {
		t.counters.with(func(v *counterValues) { v.backgroundWakePauseCount++ })
	}
}

// NoteChildUsageAttributed sums one child-usage attribution row into the rlm_child counters.
func (t *SessionTelemetry) NoteChildUsageAttributed(usage types.Usage) {
	if t == nil {
		return
	}
	cost := float64(usage.Cost.Total)
	t.counters.with(func(v *counterValues) {
		v.rlmChildUsageCount++
		v.rlmChildInputTokens += usage.Input
		v.rlmChildOutputTokens += usage.Output
		v.rlmChildCacheReadTokens += usage.CacheRead
		v.rlmChildCacheWriteTokens += usage.CacheWrite
		if !math.IsInf(cost, 0) && !math.IsNaN(cost) && cost > 0 {
			v.rlmChildCost += cost
		}
	})
}

func (t *SessionTelemetry) sessionProperties() telemetryclient.Properties {
	properties := telemetryclient.BaseProperties(t.executionMode)
	properties.Set("session_id", t.state.sessionID)
	return properties
}

// NoteArchived emits `session archived` (the daemon kill path, before End).
func (t *SessionTelemetry) NoteArchived() {
	if t == nil {
		return
	}
	t.mu.Lock()
	properties := t.sessionProperties()
	properties.Set("duration_ms", saturatingSub(t.state.now(), t.state.startedAt))
	t.mu.Unlock()
	t.client.Track("session archived", properties)
}

// End finalizes any active run, emits `agent session ended` once, and flushes.
func (t *SessionTelemetry) End(ctx context.Context) error {
	if !t.finalize() {
		return nil
	}
	return t.client.Flush(ctx)
}

// EndWithoutWaiting finalizes telemetry and asks the delivery worker to flush.
func (t *SessionTelemetry) EndWithoutWaiting() {
	if t.finalize() {
		t.client.FlushWithoutWaiting()
	}
}

func (t *SessionTelemetry) finalize() bool {
	if t == nil || !t.ended.CompareAndSwap(false, true) {
		return false
	}
	t.mu.Lock()
	if !t.state.recording {
		t.state.severOffPeriodRun()
	}
	t.finalizeRunLocked()
	properties := t.sessionProperties()
	totals := t.state.totals
	properties.Set("duration_ms", saturatingSub(t.state.now(), t.state.startedAt))
	properties.Set("prompt_count", totals.promptCount)
	properties.Set("run_count", totals.runCount)
	properties.Set("successful_run_count", totals.successfulRunCount)
	properties.Set("failed_run_count", totals.failedRunCount)
	properties.Set("aborted_run_count", totals.abortedRunCount)
	properties.Set("tool_call_count", totals.toolCallCount)
	properties.Set("video_attachment_count", totals.videoAttachmentCount)
	properties.Set("compaction_count", totals.compactionCount)
	properties.Set("model_call_count", totals.usage.modelCallCount)
	properties.Set("input_tokens", totals.usage.input)
	properties.Set("output_tokens", totals.usage.output)
	properties.Set("cache_read_tokens", totals.usage.cacheRead)
	properties.Set("cache_write_tokens", totals.usage.cacheWrite)
	properties.Set("total_tokens", totals.usage.totalTokens)
	properties.Set("terminal_outcome", "success")
	properties.Set("retry_count", totals.retryCount)
	properties.Set("failover_count", totals.failoverCount)
	properties.Set("model_error_count", totals.modelErrorCount)
	t.mu.Unlock()
	t.counters.writeInto(properties)
	t.client.Track("agent session ended", properties)
	return true
}

func saturatingSub(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}

func ptrUint(v uint64) *uint64 { return &v }

func (t *SessionTelemetry) resolveTrigger(trigger telemetryclient.RunTrigger) {
	if run := t.state.activeRun; run != nil && run.triggerPending {
		run.triggerPending = false
		run.trigger = trigger
	}
}

func (t *SessionTelemetry) handleEvent(event agent.AgentEvent) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.state
	if event.Kind == "agentStart" || event.Kind == "turnStart" {
		state.observeTurnBoundary()
		if !state.recording {
			return
		}
	} else if !state.recording {
		state.severOffPeriodRun()
		return
	}
	now := state.now()
	switch event.Kind {
	case "agentStart":
		if run := state.activeRun; run != nil && run.retryPending {
			run.retryPending = false
			run.ended = false
			run.endedAt = nil
			run.usageComplete = true
			return
		}
		t.finalizeRunLocked()
		state.activeRun = &activeRun{startedAt: now, runID: uuid.NewString(), runIndex: state.totals.runCount + 1, triggerPending: true, trigger: telemetryclient.RunTriggerUnknown, usageComplete: true, errorCategoryCounts: map[string]uint64{}, toolSummary: map[telemetryclient.ToolCategory]*toolCategoryStats{}}
	case "messageStart":
		if event.Message != nil && event.Message.Role == "user" {
			state.totals.promptCount++
			t.resolveTrigger(telemetryclient.RunTriggerPrompt)
		}
	case "turnStart":
		if run := state.activeRun; run != nil {
			if run.firstTurnStartedAt == nil {
				run.firstTurnStartedAt = ptrUint(now)
			}
			run.currentTurnStartedAt = ptrUint(now)
			run.turnCount++
		}
	case "messageUpdate":
		if state.activeRun == nil {
			return
		}
		t.resolveTrigger(telemetryclient.RunTriggerContinuation)
		run := state.activeRun
		textDelta, reasoningDelta := false, false
		if update := event.AssistantEvent; update != nil {
			textDelta = update.Kind == "textDelta" && update.Delta != ""
			reasoningDelta = update.Kind == "thinkingDelta" && update.Delta != ""
		}
		if run.firstModelEventMS == nil && run.firstTurnStartedAt != nil {
			run.firstModelEventMS = ptrUint(saturatingSub(now, *run.firstTurnStartedAt))
		}
		if run.visibleTTFTMS == nil && run.firstTurnStartedAt != nil && textDelta {
			run.visibleTTFTMS = ptrUint(saturatingSub(now, *run.firstTurnStartedAt))
		}
		if run.runToFirstTextMS == nil && textDelta {
			run.runToFirstTextMS = ptrUint(saturatingSub(now, run.startedAt))
		}
		if run.firstReasoningMS == nil && reasoningDelta && run.firstTurnStartedAt != nil {
			run.firstReasoningMS = ptrUint(saturatingSub(now, *run.firstTurnStartedAt))
		}
		if run.lastStreamEventAt != nil {
			gap := saturatingSub(now, *run.lastStreamEventAt)
			if run.maxStreamGapMS == nil || gap > *run.maxStreamGapMS {
				run.maxStreamGapMS = ptrUint(gap)
			}
		}
		run.lastStreamEventAt = ptrUint(now)
	case "messageEnd":
		if event.Message == nil || event.Message.Assistant == nil {
			return
		}
		assistant := *event.Message.Assistant
		t.resolveTrigger(telemetryclient.RunTriggerContinuation)
		isError := assistant.StopReason == agent.StopReasonError
		category := telemetryErrorCategory(&assistant)
		run := state.activeRun
		if run == nil {
			return
		}
		run.usage.add(assistant.Usage)
		run.lastAssistant = &assistant
		if run.currentTurnStartedAt != nil {
			latency := saturatingSub(now, *run.currentTurnStartedAt)
			run.currentTurnStartedAt = nil
			run.modelLatencyMS += latency
			run.maxModelLatencyMS = max(run.maxModelLatencyMS, latency)
			run.modelLatencies = append(run.modelLatencies, latency)
		}
		if isError {
			run.usageComplete = false
			run.modelErrorCount++
			if category != nil && slices.Contains(telemetryclient.ErrorCategories, *category) {
				run.errorCategoryCounts[*category]++
			}
		} else {
			run.successfulModelCallCount++
		}
		run.costUSD += assistant.Usage.Cost.Total
	case "toolExecutionStart":
		state.toolStarts[event.ToolCallID] = now
	case "toolExecutionEnd":
		var durationMS uint64
		if started, ok := state.toolStarts[event.ToolCallID]; ok {
			durationMS = saturatingSub(now, started)
			delete(state.toolStarts, event.ToolCallID)
		}
		category := telemetryclient.ToolCategoryFromToolName(event.ToolName)
		run := state.activeRun
		if run == nil {
			return
		}
		run.toolCallCount++
		if event.IsError {
			run.toolErrorCount++
		}
		if event.Result != nil {
			for _, block := range event.Result.Content {
				if block.Video != nil {
					run.videoAttachmentCount++
				}
			}
		}
		run.toolDurationMS += durationMS
		stats := run.toolSummary[category]
		if stats == nil {
			stats = &toolCategoryStats{}
			run.toolSummary[category] = stats
		}
		stats.calls++
		if event.IsError {
			stats.failures++
		}
		stats.durationMS += durationMS
		stats.maxDurationMS = max(stats.maxDurationMS, durationMS)
	case "agentEnd":
		if run := state.activeRun; run != nil {
			run.ended = true
			run.endedAt = ptrUint(now)
		}
	}
}

// telemetryRunOutcome is the TS runOutcome: aborted beats error beats success.
func telemetryRunOutcome(last *agent.AssistantMessage) string {
	if last == nil {
		return "error"
	}
	switch last.StopReason {
	case agent.StopReasonAborted:
		return "aborted"
	case agent.StopReasonError:
		return "error"
	default:
		return "success"
	}
}

// telemetryErrorCategory classifies the final assistant error; nil when the run did not error.
func telemetryErrorCategory(last *agent.AssistantMessage) *string {
	if last == nil || last.StopReason != agent.StopReasonError {
		return nil
	}
	message := ""
	if last.ErrorMessage != nil {
		message = *last.ErrorMessage
	}
	category := ErrorCategory(message)
	return &category
}

func optionalUint(value *uint64) any {
	if value == nil {
		return nil
	}
	return *value
}

func (t *SessionTelemetry) finalizeRunLocked() {
	state := t.state
	run := state.activeRun
	if run == nil {
		return
	}
	state.activeRun = nil
	now := state.now()
	runEnd := now
	if run.endedAt != nil {
		runEnd = *run.endedAt
	}
	outcome := telemetryRunOutcome(run.lastAssistant)
	state.totals.runCount++
	state.totals.toolCallCount += run.toolCallCount
	state.totals.videoAttachmentCount += run.videoAttachmentCount
	state.totals.compactionCount += run.compactionCount
	switch outcome {
	case "success":
		state.totals.successfulRunCount++
	case "aborted":
		state.totals.abortedRunCount++
	default:
		state.totals.failedRunCount++
	}
	state.totals.usage.merge(run.usage)
	state.totals.retryCount += run.retryCount
	state.totals.failoverCount += run.failoverCount
	state.totals.modelErrorCount += run.modelErrorCount

	p := telemetryclient.BaseProperties(t.executionMode)
	p.Set("session_id", state.sessionID)
	p.Set("outcome", outcome)
	p.Set("duration_ms", saturatingSub(runEnd, run.startedAt))
	p.Set("visible_ttft_ms", optionalUint(run.visibleTTFTMS))
	p.Set("first_model_event_ms", optionalUint(run.firstModelEventMS))
	p.Set("model_latency_ms", run.modelLatencyMS)
	p.Set("max_model_latency_ms", run.maxModelLatencyMS)
	p.Set("model_call_count", run.usage.modelCallCount)
	p.Set("turn_count", run.turnCount)
	p.Set("tool_call_count", run.toolCallCount)
	p.Set("tool_error_count", run.toolErrorCount)
	p.Set("input_tokens", run.usage.input)
	p.Set("output_tokens", run.usage.output)
	p.Set("cache_read_tokens", run.usage.cacheRead)
	p.Set("cache_write_tokens", run.usage.cacheWrite)
	p.Set("total_tokens", run.usage.totalTokens)
	p.Set("compaction_count", run.compactionCount)
	p.Set("retry_count", run.retryCount)
	p.Set("failover_count", run.failoverCount)
	var provider *string
	modelCategory := "unknown"
	if run.lastAssistant != nil {
		provider = &run.lastAssistant.Provider
		modelCategory = ModelCategory(run.lastAssistant.Model)
	}
	p.Set("provider_category", ProviderCategory(provider))
	p.Set("model_category", modelCategory)
	if category := telemetryErrorCategory(run.lastAssistant); category != nil {
		p.Set("error_category", *category)
	} else {
		p.Set("error_category", nil)
	}
	p.Set("run_id", run.runID)
	p.Set("run_index", run.runIndex)
	p.Set("trigger", run.trigger.AsStr())
	p.Set("stop_reason", telemetryStopReason(run.lastAssistant))
	p.Set("terminal_outcome", telemetryTerminalOutcome(outcome))
	p.Set("successful_model_call_count", run.successfulModelCallCount)
	if run.usage.modelCallCount > 0 {
		p.Set("usage_complete", run.usageComplete)
	}
	if run.usageComplete && run.usage.modelCallCount > 0 && run.costUSD > 0 {
		p.Set("estimated_cost_usd", run.costUSD)
	}
	if run.lastAssistant != nil && run.lastAssistant.StopReason == agent.StopReasonError {
		message := ""
		if run.lastAssistant.ErrorMessage != nil {
			message = *run.lastAssistant.ErrorMessage
		}
		p.Set("error_subtype", ClassifyErrorMessage(message).Subtype)
	}
	p.Set("first_reasoning_ms", optionalUint(run.firstReasoningMS))
	p.Set("run_to_first_text_ms", optionalUint(run.runToFirstTextMS))
	p.Set("tool_duration_ms", run.toolDurationMS)
	p.Set("retry_wait_ms", run.retryWaitMS)
	p.Set("max_stream_gap_ms", optionalUint(run.maxStreamGapMS))
	p.Set("compaction_duration_ms", run.compactionDurationMS)
	var median *uint64
	if len(run.modelLatencies) > 0 {
		slices.Sort(run.modelLatencies)
		median = &run.modelLatencies[(len(run.modelLatencies)-1)/2]
	}
	p.Set("model_latency_p50_ms", optionalUint(median))
	p.Set("model_error_count", run.modelErrorCount)
	for category, count := range run.errorCategoryCounts {
		p.Set(fmt.Sprintf("error_%s_count", category), count)
	}
	for category, stats := range run.toolSummary {
		var prefix string
		switch category {
		case telemetryclient.ToolCategoryMcp:
			prefix = "mcp_tool"
		case telemetryclient.ToolCategoryCustom, telemetryclient.ToolCategoryUnknown:
			prefix = "custom_tool"
		default:
			prefix = "tool_" + category.AsStr()
		}
		for _, pair := range []struct {
			suffix string
			value  uint64
		}{{"call_count", stats.calls}, {"error_count", stats.failures}, {"duration_ms", stats.durationMS}, {"max_duration_ms", stats.maxDurationMS}} {
			key := prefix + "_" + pair.suffix
			total := uint64(0)
			if existing, ok := p.Get(key); ok {
				total, _ = existing.(uint64)
			}
			if pair.suffix == "max_duration_ms" {
				p.Set(key, max(total, pair.value))
			} else {
				p.Set(key, total+pair.value)
			}
		}
	}
	t.client.Track("agent run completed", p)
}

func telemetryTerminalOutcome(outcome string) string {
	switch outcome {
	case "success":
		return "success"
	case "error":
		return "error"
	case "aborted":
		return "cancelled"
	default:
		return "unknown"
	}
}

func telemetryStopReason(last *agent.AssistantMessage) string {
	if last == nil {
		return "unknown"
	}
	switch last.StopReason {
	case agent.StopReasonStop:
		return "stop"
	case agent.StopReasonLength:
		return "length"
	case agent.StopReasonToolUse:
		return "toolUse"
	case agent.StopReasonError:
		return "error"
	case agent.StopReasonAborted:
		return "aborted"
	default:
		return "unknown"
	}
}

// BuildTelemetryClient builds the session telemetry client from settings: the local JSONL
// mirror (default on) behind the live switch re-read before every delivery pass. A broken
// install id falls back to a no-op client.
func BuildTelemetryClient(settings *SettingsManager, agentDir string) *telemetryclient.TelemetryClient {
	config := telemetryclient.NewTelemetryClientConfig("disabled")
	id, err := telemetryclient.InstallID(agentDir)
	if err != nil {
		config.Sinks = []telemetryclient.TelemetrySink{telemetryclient.NoopSink{}}
		return telemetryclient.NewTelemetryClient(config)
	}
	config.InstallID = id
	localMirror := true
	if telemetry := settings.Settings().telemetry; telemetry != nil && telemetry.LocalMirror != nil {
		localMirror = *telemetry.LocalMirror
	}
	if localMirror {
		config.Sinks = append(config.Sinks, telemetryclient.NewFileSink(agentDir))
	}
	live := settings.Reopen()
	config.Enabled = func() bool { return ResolveTelemetrySwitch(live.Reopen().TelemetryEnabledSetting()).Enabled() }
	return telemetryclient.NewTelemetryClient(config)
}

// TelemetryEnabledSwitch is the recording seams' live opt-out switch.
func TelemetryEnabledSwitch(cwd, agentDir string) *RecordingSwitch {
	settings := NewSettingsManager(NewFileSettingsStorage(cwd, agentDir))
	return &RecordingSwitch{Enabled: func() bool { return ResolveTelemetrySwitch(settings.Reopen().TelemetryEnabledSetting()).Enabled() }}
}
