package telemetry

import (
	"encoding/json"
	"math"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

var ErrorCategories = []string{"authentication", "rate_limit", "timeout", "context_limit", "network", "provider_unavailable", "other"}
var ErrorSubtypes = []string{"credential_missing", "credential_invalid", "credential_expired", "authentication_rejected", "permission_denied", "model_access_denied", "insufficient_balance", "quota_exceeded", "rate_limited", "network_error", "timeout", "provider_unavailable", "refusal", "malformed_response", "stream_drop", "context_limit", "configuration_error", "filesystem_error", "session_unavailable", "cancelled", "unknown"}
var ToolCategories = []string{"read", "write", "edit", "bash", "grep", "find", "ls", "ipython", "mcp", "custom", "unknown"}
var TerminalOutcomes = []string{"success", "error", "cancelled", "shutdown_interrupted", "unknown"}
var RunTriggers = []string{"prompt", "continuation", "unknown"}
var RunOutcomes = []string{"success", "error", "aborted"}
var StopReasons = []string{"stop", "length", "toolUse", "error", "aborted", "unknown"}
var ProviderCategories = []string{"anthropic", "openai", "google", "openrouter", "bedrock", "vertex", "mistral", "groq", "xai", "custom", "unknown"}
var ModelCategories = []string{"claude", "gpt", "o1", "o3", "o4", "gemini", "glm", "kimi", "qwen", "deepseek", "llama", "mistral", "custom", "unknown"}
var AuthCategories = []string{"oauth", "api_key", "mcp_static_token", "runtime_api_key", "environment", "models_json", "fallback", "stale", "stored", "none", "unknown"}
var FeatureNames = []string{"model", "login", "logout", "effort", "goal", "goal_control", "agent_tree", "new", "resume", "fork", "clone", "tree", "feedback", "edit_context"}
var FeatureOutcomes = []string{"initiated", "completed", "failed", "canceled", "unavailable"}
var OnboardingStages = []string{"entry", "provider_selection", "credential_discovery", "credential_validation", "model_access", "ready", "exit"}
var OnboardingOutcomes = []string{"initiated", "completed", "failed", "canceled", "skipped", "configured", "unavailable", "provider_switched"}
var OnboardingEntryReasons = []string{"first_setup", "existing_configuration", "previously_shown", "reentered"}
var AcquisitionMethods = []string{"existing_configuration", "oauth", "api_key_entry", "external_credentials", "unknown"}
var ValidationScopes = []string{"configuration", "identity_scope", "selected_context", "inference", "unchecked"}
var TimingScopes = []string{"system_work", "elapsed_including_user_wait"}
var ReadyKinds = []string{"interactive", "headless"}
var InputStages = []string{"received", "queued", "preparation", "dispatch", "admitted", "terminal", "submitted", "rejected", "first_visible_status", "cancellation_to_idle"}
var StartupStages = []string{"ui_ready", "session_attach", "configuration_load", "credential_validation", "session_ui_rebind"}
var StartupOutcomes = []string{"completed", "failed"}
var StartupKinds = []string{"cold", "warm_attach", "resumed", "unknown"}
var BuildChannels = []string{"release", "prerelease", "development", "unknown"}
var WorkloadOrigins = []string{"interactive", "automated", "internal", "test", "unknown"}

type PropKind string

const (
	PropEnum          PropKind = "enum"
	PropNumber        PropKind = "number"
	PropCost          PropKind = "cost"
	PropBoolean       PropKind = "boolean"
	PropUUID          PropKind = "uuid"
	PropVersion       PropKind = "version"
	PropBoundedString PropKind = "bounded_string"
	PropPrimitiveMap  PropKind = "primitive_map"
	PropString        PropKind = "string"
)

type PropertyRule struct {
	Kind     PropKind
	Required bool
	Values   []string
	Fallback string
	Max      uint64
	MaxFloat float64
	Integer  bool
	Nullable bool
	MaxBytes int
}

type EventRule struct {
	Name       string
	Properties map[string]PropertyRule
	Since      uint64
}

var baseProperties = map[string]PropertyRule{
	"version":            PropertyRule{Kind: PropVersion, Required: false},
	"schema_version":     PropertyRule{Kind: PropNumber, Required: true, Max: 1_000_000, Integer: true, Nullable: false},
	"schema_revision":    PropertyRule{Kind: PropNumber, Required: false, Max: 10_000, Integer: true, Nullable: false},
	"build_channel":      PropertyRule{Kind: PropEnum, Required: false, Values: BuildChannels, Fallback: "unknown", Nullable: false},
	"workload_origin":    PropertyRule{Kind: PropEnum, Required: false, Values: WorkloadOrigins, Fallback: "unknown", Nullable: false},
	"os_family":          PropertyRule{Kind: PropBoundedString, Required: false, MaxBytes: 32},
	"architecture":       PropertyRule{Kind: PropBoundedString, Required: false, MaxBytes: 32},
	"install_method":     PropertyRule{Kind: PropBoundedString, Required: false, MaxBytes: 32},
	"execution_mode":     PropertyRule{Kind: PropBoundedString, Required: false, MaxBytes: 32},
	"libc":               PropertyRule{Kind: PropEnum, Required: false, Values: []string{"glibc", "musl", "none", "unknown"}, Fallback: "unknown", Nullable: false},
	"libc_version":       PropertyRule{Kind: PropBoundedString, Required: false, MaxBytes: 32},
	"cpu_baseline":       PropertyRule{Kind: PropEnum, Required: false, Values: []string{"avx2", "no_avx2", "avx2_assumed", "not_applicable", "unknown"}, Fallback: "unknown", Nullable: false},
	"os_release":         PropertyRule{Kind: PropBoundedString, Required: false, MaxBytes: 64},
	"os_product_version": PropertyRule{Kind: PropBoundedString, Required: false, MaxBytes: 32},
}

var eventRules = []EventRule{
	EventRule{Name: "harness refinements changed", Since: 2, Properties: map[string]PropertyRule{
		"enabled": PropertyRule{Kind: PropBoolean, Required: true, Nullable: false},
	}},
	EventRule{Name: "child settings changed", Since: 2, Properties: map[string]PropertyRule{
		"setting": PropertyRule{Kind: PropEnum, Required: true, Values: []string{"models", "effort"}, Fallback: "models", Nullable: false},
	}},
	EventRule{Name: "global model settings changed", Since: 2, Properties: map[string]PropertyRule{}},
	EventRule{Name: "session prompt segments changed", Since: 2, Properties: map[string]PropertyRule{}},
	EventRule{Name: "web search provider changed", Since: 2, Properties: map[string]PropertyRule{
		"provider": PropertyRule{Kind: PropEnum, Required: true, Values: []string{"serper", "eco", "chatgpt", "claude"}, Fallback: "serper", Nullable: false},
	}},
	EventRule{Name: "web ui started", Since: 2, Properties: map[string]PropertyRule{
		"open_browser": PropertyRule{Kind: PropBoolean, Required: true, Nullable: false},
	}},
	EventRule{Name: "web credential flow finished", Since: 2, Properties: map[string]PropertyRule{
		"flow":    PropertyRule{Kind: PropEnum, Required: true, Values: []string{"provider_key", "provider_login", "provider_logout", "mcp_login", "mcp_paste", "mcp_key", "mcp_logout"}, Fallback: "provider_key", Nullable: false},
		"outcome": PropertyRule{Kind: PropEnum, Required: true, Values: []string{"status", "error", "cancelled"}, Fallback: "status", Nullable: false},
	}},
	EventRule{Name: "agent started", Since: 1, Properties: map[string]PropertyRule{
		"session_id":         PropertyRule{Kind: PropUUID, Required: true},
		"skill_count":        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"python_skill_count": PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
	}},
	EventRule{Name: "agent run completed", Since: 1, Properties: map[string]PropertyRule{
		"session_id":                       PropertyRule{Kind: PropUUID, Required: true},
		"outcome":                          PropertyRule{Kind: PropEnum, Required: true, Values: RunOutcomes, Fallback: "error", Nullable: false},
		"duration_ms":                      PropertyRule{Kind: PropNumber, Required: true, Max: 31_536_000_000, Integer: true, Nullable: true},
		"visible_ttft_ms":                  PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"first_model_event_ms":             PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"model_latency_ms":                 PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"max_model_latency_ms":             PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"model_call_count":                 PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"turn_count":                       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_call_count":                  PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_error_count":                 PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"input_tokens":                     PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000_000_000, Integer: true, Nullable: false},
		"output_tokens":                    PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000_000_000, Integer: true, Nullable: false},
		"cache_read_tokens":                PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000_000_000, Integer: true, Nullable: false},
		"cache_write_tokens":               PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000_000_000, Integer: true, Nullable: false},
		"total_tokens":                     PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000_000_000, Integer: true, Nullable: false},
		"compaction_count":                 PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"retry_count":                      PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"failover_count":                   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"provider_category":                PropertyRule{Kind: PropEnum, Required: false, Values: ProviderCategories, Fallback: "custom", Nullable: false},
		"model_category":                   PropertyRule{Kind: PropEnum, Required: false, Values: ModelCategories, Fallback: "custom", Nullable: false},
		"error_category":                   PropertyRule{Kind: PropEnum, Required: false, Values: ErrorCategories, Fallback: "other", Nullable: true},
		"run_id":                           PropertyRule{Kind: PropUUID, Required: false},
		"run_index":                        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"trigger":                          PropertyRule{Kind: PropEnum, Required: false, Values: RunTriggers, Fallback: "unknown", Nullable: false},
		"stop_reason":                      PropertyRule{Kind: PropEnum, Required: false, Values: StopReasons, Fallback: "unknown", Nullable: false},
		"terminal_outcome":                 PropertyRule{Kind: PropEnum, Required: false, Values: TerminalOutcomes, Fallback: "unknown", Nullable: false},
		"successful_model_call_count":      PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"usage_complete":                   PropertyRule{Kind: PropBoolean, Required: false, Nullable: false},
		"estimated_cost_usd":               PropertyRule{Kind: PropCost, Required: false, MaxFloat: 1_000_000, Nullable: true},
		"error_subtype":                    PropertyRule{Kind: PropEnum, Required: false, Values: ErrorSubtypes, Fallback: "unknown", Nullable: false},
		"first_reasoning_ms":               PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"run_to_first_text_ms":             PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_duration_ms":                 PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"retry_wait_ms":                    PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"compaction_duration_ms":           PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"max_stream_gap_ms":                PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"model_latency_p50_ms":             PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"model_error_count":                PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"error_authentication_count":       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"error_rate_limit_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"error_timeout_count":              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"error_context_limit_count":        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"error_network_count":              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"error_provider_unavailable_count": PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"error_other_count":                PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_read_call_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_read_error_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_read_duration_ms":            PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_read_max_duration_ms":        PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_write_call_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_write_error_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_write_duration_ms":           PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_write_max_duration_ms":       PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_edit_call_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_edit_error_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_edit_duration_ms":            PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_edit_max_duration_ms":        PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_bash_call_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_bash_error_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_bash_duration_ms":            PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_bash_max_duration_ms":        PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_grep_call_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_grep_error_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_grep_duration_ms":            PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_grep_max_duration_ms":        PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_find_call_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_find_error_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_find_duration_ms":            PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_find_max_duration_ms":        PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_ls_call_count":               PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_ls_error_count":              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_ls_duration_ms":              PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_ls_max_duration_ms":          PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_ipython_call_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_ipython_error_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_ipython_duration_ms":         PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"tool_ipython_max_duration_ms":     PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"mcp_tool_call_count":              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"mcp_tool_error_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"mcp_tool_duration_ms":             PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"mcp_tool_max_duration_ms":         PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"custom_tool_call_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"custom_tool_error_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"custom_tool_duration_ms":          PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"custom_tool_max_duration_ms":      PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
	}},
	EventRule{Name: "agent session ended", Since: 1, Properties: map[string]PropertyRule{
		"session_id":                             PropertyRule{Kind: PropUUID, Required: true},
		"duration_ms":                            PropertyRule{Kind: PropNumber, Required: true, Max: 31_536_000_000, Integer: true, Nullable: true},
		"prompt_count":                           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"run_count":                              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"successful_run_count":                   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"failed_run_count":                       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"aborted_run_count":                      PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tool_call_count":                        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"video_attachment_count":                 PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"compaction_count":                       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"model_call_count":                       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"input_tokens":                           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000_000_000, Integer: true, Nullable: false},
		"output_tokens":                          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000_000_000, Integer: true, Nullable: false},
		"cache_read_tokens":                      PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000_000_000, Integer: true, Nullable: false},
		"cache_write_tokens":                     PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000_000_000, Integer: true, Nullable: false},
		"total_tokens":                           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000_000_000, Integer: true, Nullable: false},
		"terminal_outcome":                       PropertyRule{Kind: PropEnum, Required: false, Values: TerminalOutcomes, Fallback: "unknown", Nullable: false},
		"retry_count":                            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"failover_count":                         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"model_error_count":                      PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"skill_use_count":                        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"background_wake_pause_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"mcp_connector_use_count":                PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"group_harness_entry_created_count":      PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"kernel_bootstrap_count":                 PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"kernel_bootstrap_cold_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"kernel_bootstrap_failed_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"kernel_bootstrap_max_ms":                PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"rlm_child_usage_count":                  PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"rlm_child_input_tokens":                 PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000_000_000, Integer: true, Nullable: false},
		"rlm_child_output_tokens":                PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000_000_000, Integer: true, Nullable: false},
		"rlm_child_cache_read_tokens":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000_000_000, Integer: true, Nullable: false},
		"rlm_child_cache_write_tokens":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000_000_000, Integer: true, Nullable: false},
		"rlm_child_cost":                         PropertyRule{Kind: PropCost, Required: false, MaxFloat: 1_000_000, Nullable: true},
		"feature_model_initiated_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_model_completed_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_model_failed_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_model_canceled_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_model_unavailable_count":        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_login_initiated_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_login_completed_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_login_failed_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_login_canceled_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_login_unavailable_count":        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_logout_initiated_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_logout_completed_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_logout_failed_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_logout_canceled_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_logout_unavailable_count":       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_effort_initiated_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_effort_completed_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_effort_failed_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_effort_canceled_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_effort_unavailable_count":       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_initiated_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_completed_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_failed_count":              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_canceled_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_unavailable_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_control_initiated_count":   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_control_completed_count":   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_control_failed_count":      PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_control_canceled_count":    PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_control_unavailable_count": PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_agent_tree_initiated_count":     PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_agent_tree_completed_count":     PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_agent_tree_failed_count":        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_agent_tree_canceled_count":      PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_agent_tree_unavailable_count":   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_new_initiated_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_new_completed_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_new_failed_count":               PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_new_canceled_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_new_unavailable_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_resume_initiated_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_resume_completed_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_resume_failed_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_resume_canceled_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_resume_unavailable_count":       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_fork_initiated_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_fork_completed_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_fork_failed_count":              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_fork_canceled_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_fork_unavailable_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_clone_initiated_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_clone_completed_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_clone_failed_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_clone_canceled_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_clone_unavailable_count":        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_edit_context_initiated_count":   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_edit_context_completed_count":   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_edit_context_failed_count":      PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_edit_context_canceled_count":    PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_edit_context_unavailable_count": PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_tree_initiated_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_tree_completed_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_tree_failed_count":              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_tree_canceled_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_tree_unavailable_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_feedback_initiated_count":       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_feedback_completed_count":       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_feedback_failed_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_feedback_canceled_count":        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_feedback_unavailable_count":     PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
	}},
	EventRule{Name: "agent command used", Since: 1, Properties: map[string]PropertyRule{
		"command_name": PropertyRule{Kind: PropBoundedString, Required: true, MaxBytes: 64},
	}},
	EventRule{Name: "autocompact threshold changed", Since: 2, Properties: map[string]PropertyRule{
		"threshold_percent": PropertyRule{Kind: PropNumber, Required: true, Max: 100, Integer: false, Nullable: false},
	}},
	EventRule{Name: "onboarding stage", Since: 2, Properties: map[string]PropertyRule{
		"onboarding_id":      PropertyRule{Kind: PropUUID, Required: true},
		"stage":              PropertyRule{Kind: PropEnum, Required: true, Values: OnboardingStages, Fallback: "unknown", Nullable: false},
		"outcome":            PropertyRule{Kind: PropEnum, Required: true, Values: OnboardingOutcomes, Fallback: "unknown", Nullable: false},
		"duration_ms":        PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"auth_category":      PropertyRule{Kind: PropEnum, Required: false, Values: AuthCategories, Fallback: "none", Nullable: false},
		"acquisition_method": PropertyRule{Kind: PropEnum, Required: false, Values: AcquisitionMethods, Fallback: "unknown", Nullable: false},
		"validation_scope":   PropertyRule{Kind: PropEnum, Required: false, Values: ValidationScopes, Fallback: "unchecked", Nullable: false},
		"entry_reason":       PropertyRule{Kind: PropEnum, Required: false, Values: OnboardingEntryReasons, Fallback: "unknown", Nullable: false},
		"timing_scope":       PropertyRule{Kind: PropEnum, Required: false, Values: TimingScopes, Fallback: "system_work", Nullable: false},
	}},
	EventRule{Name: "onboarding completed", Since: 1, Properties: map[string]PropertyRule{
		"duration_ms":       PropertyRule{Kind: PropNumber, Required: true, Max: 31_536_000_000, Integer: true, Nullable: true},
		"outcome":           PropertyRule{Kind: PropEnum, Required: true, Values: RunOutcomes, Fallback: "error", Nullable: false},
		"auth_category":     PropertyRule{Kind: PropEnum, Required: true, Values: AuthCategories, Fallback: "none", Nullable: false},
		"provider_category": PropertyRule{Kind: PropEnum, Required: false, Values: ProviderCategories, Fallback: "unknown", Nullable: false},
		"onboarding_id":     PropertyRule{Kind: PropUUID, Required: false},
	}},
	EventRule{Name: "agent startup stage", Since: 2, Properties: map[string]PropertyRule{
		"stage":        PropertyRule{Kind: PropEnum, Required: true, Values: StartupStages, Fallback: "unknown", Nullable: false},
		"outcome":      PropertyRule{Kind: PropEnum, Required: true, Values: StartupOutcomes, Fallback: "failed", Nullable: false},
		"duration_ms":  PropertyRule{Kind: PropNumber, Required: true, Max: 31_536_000_000, Integer: true, Nullable: true},
		"startup_kind": PropertyRule{Kind: PropEnum, Required: false, Values: StartupKinds, Fallback: "unknown", Nullable: false},
		"timing_scope": PropertyRule{Kind: PropEnum, Required: false, Values: TimingScopes, Fallback: "system_work", Nullable: false},
	}},
	EventRule{Name: "startup", Since: 1, Properties: map[string]PropertyRule{
		"duration_ms":    PropertyRule{Kind: PropNumber, Required: true, Max: 31_536_000_000, Integer: true, Nullable: true},
		"phase_timings":  PropertyRule{Kind: PropPrimitiveMap, Required: true},
		"execution_mode": PropertyRule{Kind: PropBoundedString, Required: true, MaxBytes: 32},
	}},
	EventRule{Name: "daemon event", Since: 1, Properties: map[string]PropertyRule{
		"kind":                               PropertyRule{Kind: PropBoundedString, Required: true, MaxBytes: 64},
		"exit_reason":                        PropertyRule{Kind: PropEnum, Required: false, Values: []string{"normal", "crash"}, Fallback: "crash", Nullable: false},
		"count":                              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"source":                             PropertyRule{Kind: PropBoundedString, Required: false, MaxBytes: 32},
		"adopted_live":                       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"revived":                            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"skipped_idle":                       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"stopped":                            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"failed":                             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"window_ms":                          PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"worker_exited_normal_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"worker_exited_crash_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"worker_restarted_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"worker_overloaded_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"attach_count":                       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"reattach_count":                     PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"detach_count":                       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"registration_refused_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"session_rebound_count":              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"root_identity_persist_failed_count": PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"saved_sessions_list_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"saved_sessions_usage_rows_max":      PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
	}},
	EventRule{Name: "model refused", Since: 1, Properties: map[string]PropertyRule{
		"surface":           PropertyRule{Kind: PropEnum, Required: true, Values: []string{"set_model", "cycle_model", "spawn", "create_session", "session_start"}, Fallback: "session_start", Nullable: false},
		"provider_category": PropertyRule{Kind: PropEnum, Required: false, Values: ProviderCategories, Fallback: "custom", Nullable: false},
		"model_category":    PropertyRule{Kind: PropEnum, Required: false, Values: ModelCategories, Fallback: "custom", Nullable: false},
	}},
	EventRule{Name: "plugin router used", Since: 1, Properties: map[string]PropertyRule{
		"outcome":           PropertyRule{Kind: PropEnum, Required: true, Values: []string{"routed", "failed"}, Fallback: "failed", Nullable: false},
		"provider_category": PropertyRule{Kind: PropEnum, Required: false, Values: ProviderCategories, Fallback: "custom", Nullable: false},
		"model_category":    PropertyRule{Kind: PropEnum, Required: false, Values: ModelCategories, Fallback: "custom", Nullable: false},
	}},
	EventRule{Name: "provider status viewed", Since: 1, Properties: map[string]PropertyRule{
		"provider_count": PropertyRule{Kind: PropNumber, Required: true, Max: 1_000_000, Integer: true, Nullable: false},
		"error_count":    PropertyRule{Kind: PropNumber, Required: true, Max: 1_000_000, Integer: true, Nullable: false},
		"refresh":        PropertyRule{Kind: PropBoolean, Required: true, Nullable: false},
	}},
	EventRule{Name: "session archived", Since: 1, Properties: map[string]PropertyRule{
		"session_id":  PropertyRule{Kind: PropUUID, Required: true},
		"duration_ms": PropertyRule{Kind: PropNumber, Required: true, Max: 31_536_000_000, Integer: true, Nullable: true},
	}},
	EventRule{Name: "tui exit", Since: 1, Properties: map[string]PropertyRule{
		"exit_reason":                            PropertyRule{Kind: PropEnum, Required: true, Values: []string{"ctrl_c_twice", "ctrl_d", "session_request", "daemon_closed"}, Fallback: "daemon_closed", Nullable: false},
		"turn_active":                            PropertyRule{Kind: PropBoolean, Required: true, Nullable: false},
		"tui_scroll_count":                       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_live_tool_timer_count":              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_selection_count":                    PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_click_count":                        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_menu_open_count":                    PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_activity_open_count":                PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_subagents_open_count":               PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_scoped_agent_count":                 PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_image_paste_count":                  PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_input_queued_count":                 PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_queue_edit_count":                   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_prompt_stash_count":                 PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_bash_shortcut_count":                PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_bash_bang_count":                    PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_external_editor_count":              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_scoped_models_count":                PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_suspend_count":                      PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_agents_action_count":                PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_agents_content_search_count":        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"tui_enhanced_keys_kitty":                PropertyRule{Kind: PropBoolean, Required: false, Nullable: false},
		"tui_enhanced_keys_modify_other_keys":    PropertyRule{Kind: PropBoolean, Required: false, Nullable: false},
		"tui_hyperlinks_enabled":                 PropertyRule{Kind: PropBoolean, Required: false, Nullable: false},
		"feature_model_initiated_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_model_completed_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_model_failed_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_model_canceled_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_model_unavailable_count":        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_login_initiated_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_login_completed_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_login_failed_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_login_canceled_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_login_unavailable_count":        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_logout_initiated_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_logout_completed_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_logout_failed_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_logout_canceled_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_logout_unavailable_count":       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_effort_initiated_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_effort_completed_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_effort_failed_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_effort_canceled_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_effort_unavailable_count":       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_initiated_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_completed_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_failed_count":              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_canceled_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_unavailable_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_control_initiated_count":   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_control_completed_count":   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_control_failed_count":      PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_control_canceled_count":    PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_goal_control_unavailable_count": PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_agent_tree_initiated_count":     PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_agent_tree_completed_count":     PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_agent_tree_failed_count":        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_agent_tree_canceled_count":      PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_agent_tree_unavailable_count":   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_new_initiated_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_new_completed_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_new_failed_count":               PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_new_canceled_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_new_unavailable_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_resume_initiated_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_resume_completed_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_resume_failed_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_resume_canceled_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_resume_unavailable_count":       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_fork_initiated_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_fork_completed_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_fork_failed_count":              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_fork_canceled_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_fork_unavailable_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_clone_initiated_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_clone_completed_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_clone_failed_count":             PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_clone_canceled_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_clone_unavailable_count":        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_edit_context_initiated_count":   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_edit_context_completed_count":   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_edit_context_failed_count":      PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_edit_context_canceled_count":    PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_edit_context_unavailable_count": PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_tree_initiated_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_tree_completed_count":           PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_tree_failed_count":              PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_tree_canceled_count":            PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_tree_unavailable_count":         PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_feedback_initiated_count":       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_feedback_completed_count":       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_feedback_failed_count":          PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_feedback_canceled_count":        PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"feature_feedback_unavailable_count":     PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"input_received_count":                   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"input_queued_count":                     PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"input_preparation_count":                PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"input_dispatch_count":                   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"input_admitted_count":                   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"input_terminal_count":                   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"input_submitted_count":                  PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"input_rejected_count":                   PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"input_first_visible_status_count":       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"input_cancellation_to_idle_count":       PropertyRule{Kind: PropNumber, Required: false, Max: 1_000_000, Integer: true, Nullable: false},
		"input_received_max_ms":                  PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"input_queued_max_ms":                    PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"input_preparation_max_ms":               PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"input_dispatch_max_ms":                  PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"input_admitted_max_ms":                  PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"input_terminal_max_ms":                  PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"input_submitted_max_ms":                 PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"input_rejected_max_ms":                  PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"input_first_visible_status_max_ms":      PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
		"input_cancellation_to_idle_max_ms":      PropertyRule{Kind: PropNumber, Required: false, Max: 31_536_000_000, Integer: true, Nullable: true},
	}},
	EventRule{Name: "tui ipython bash rendered", Since: 2, Properties: map[string]PropertyRule{
		"bash_lines": PropertyRule{Kind: PropNumber, Required: true, Max: 1_000_000, Integer: true, Nullable: false},
		"cell_lines": PropertyRule{Kind: PropNumber, Required: true, Max: 1_000_000, Integer: true, Nullable: false},
		"count":      PropertyRule{Kind: PropNumber, Required: true, Max: 1_000_000, Integer: true, Nullable: false},
	}},
}

var rules = func() map[string]EventRule {
	out := make(map[string]EventRule, len(eventRules))
	for _, rule := range eventRules {
		out[rule.Name] = rule
	}
	return out
}()

func Catalog() []EventRule                 { return append([]EventRule(nil), eventRules...) }
func Lookup(name string) (EventRule, bool) { rule, ok := rules[name]; return rule, ok }
func FeatureOutcomeKey(feature, outcome string) (string, bool) {
	if !contains(FeatureNames, feature) || !contains(FeatureOutcomes, outcome) {
		return "", false
	}
	return "feature_" + feature + "_" + outcome + "_count", true
}
func InputStageKey(stage string) (string, bool) {
	if !contains(InputStages, stage) {
		return "", false
	}
	return "input_" + stage, true
}
func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// Sanitize normalizes a catalogued event and leaves uncatalogued events unchanged.
func Sanitize(name string, properties Properties) int {
	rule, ok := rules[name]
	if !ok {
		return 0
	}
	adjusted := 0
	normalized := make(Properties, len(properties))
	for key, value := range properties {
		property, base := baseProperties[key]
		known := base
		if !known {
			property, known = rule.Properties[key]
		}
		if !known {
			adjusted++
			continue
		}
		value, valid := normalize(property, value)
		if !valid {
			adjusted++
			continue
		}
		if !base && !sameValue(properties[key], value) {
			adjusted++
		}
		normalized[key] = value
	}
	for key := range properties {
		delete(properties, key)
	}
	for key, value := range normalized {
		properties[key] = value
	}
	return adjusted
}

func normalize(rule PropertyRule, value any) (any, bool) {
	switch rule.Kind {
	case PropEnum:
		if value == nil && rule.Nullable {
			return nil, true
		}
		text, ok := value.(string)
		if ok && contains(rule.Values, text) {
			return text, true
		}
		return rule.Fallback, true
	case PropNumber:
		if value == nil && rule.Nullable {
			return nil, true
		}
		return normalizeNumber(rule, value)
	case PropCost:
		if value == nil && rule.Nullable {
			return nil, true
		}
		number, ok := floatValue(value)
		if !ok {
			return nil, false
		}
		if math.IsNaN(number) || math.IsInf(number, 0) || number < 0 {
			number = 0
		}
		if number > rule.MaxFloat {
			number = rule.MaxFloat
		}
		return number, true
	case PropBoolean:
		if _, ok := value.(bool); ok {
			return value, true
		}
		if value == nil && rule.Nullable {
			return nil, true
		}
		return nil, false
	case PropUUID:
		text, ok := value.(string)
		return text, ok && isUUID(text)
	case PropVersion:
		text, ok := value.(string)
		if !ok {
			return nil, false
		}
		return capString(text, 64), true
	case PropBoundedString:
		text, ok := value.(string)
		if !ok {
			return nil, false
		}
		return capString(text, rule.MaxBytes), true
	case PropPrimitiveMap:
		var values map[string]any
		switch object := value.(type) {
		case map[string]any:
			values = object
		case Properties:
			values = map[string]any(object)
		default:
			return nil, false
		}
		for _, item := range values {
			if !isPrimitive(item) {
				return nil, false
			}
		}
		return value, true
	default:
		return nil, false
	}
}

func normalizeNumber(rule PropertyRule, value any) (any, bool) {
	switch number := value.(type) {
	case uint64:
		return minUint(number, rule.Max), true
	case uint:
		return minUint(uint64(number), rule.Max), true
	case uint8:
		return minUint(uint64(number), rule.Max), true
	case uint16:
		return minUint(uint64(number), rule.Max), true
	case uint32:
		return minUint(uint64(number), rule.Max), true
	case int:
		return normalizeSigned(rule, int64(number))
	case int8:
		return normalizeSigned(rule, int64(number))
	case int16:
		return normalizeSigned(rule, int64(number))
	case int32:
		return normalizeSigned(rule, int64(number))
	case int64:
		return normalizeSigned(rule, number)
	case json.Number:
		if integer, err := number.Int64(); err == nil {
			return normalizeSigned(rule, integer)
		}
		if integer, err := strconv.ParseUint(number.String(), 10, 64); err == nil {
			return minUint(integer, rule.Max), true
		}
		if rule.Integer {
			return nil, false
		}
		floating, err := number.Float64()
		if err != nil {
			return nil, false
		}
		return normalizeFloat(rule, floating), true
	case float64:
		if rule.Integer {
			return nil, false
		}
		return normalizeFloat(rule, number), true
	case float32:
		if rule.Integer {
			return nil, false
		}
		return normalizeFloat(rule, float64(number)), true
	default:
		return nil, false
	}
}
func normalizeSigned(rule PropertyRule, number int64) (any, bool) {
	if number < 0 {
		return nil, false
	}
	return minUint(uint64(number), rule.Max), true
}
func normalizeFloat(rule PropertyRule, number float64) float64 {
	if math.IsNaN(number) || math.IsInf(number, 0) || number < 0 {
		return 0
	}
	if number > float64(rule.Max) {
		return float64(rule.Max)
	}
	return number
}
func minUint(value, maximum uint64) uint64 {
	if value > maximum {
		return maximum
	}
	return value
}
func floatValue(value any) (float64, bool) {
	switch number := value.(type) {
	case json.Number:
		f, err := number.Float64()
		return f, err == nil
	case float64:
		return number, true
	case float32:
		return float64(number), true
	case int:
		return float64(number), true
	case int8:
		return float64(number), true
	case int16:
		return float64(number), true
	case int32:
		return float64(number), true
	case int64:
		return float64(number), true
	case uint:
		return float64(number), true
	case uint8:
		return float64(number), true
	case uint16:
		return float64(number), true
	case uint32:
		return float64(number), true
	case uint64:
		return float64(number), true
	default:
		return 0, false
	}
}
func sameValue(left, right any) bool {
	leftNumber, leftNumeric := floatValue(left)
	rightNumber, rightNumeric := floatValue(right)
	if leftNumeric && rightNumeric {
		return leftNumber == rightNumber && isFloat(left) == isFloat(right)
	}
	return reflect.DeepEqual(left, right)
}
func isFloat(value any) bool {
	switch value.(type) {
	case float32, float64:
		return true
	case json.Number:
		number := value.(json.Number)
		return strings.ContainsAny(number.String(), ".eE")
	default:
		return false
	}
}
func isUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, character := range value {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if character != '-' {
				return false
			}
			continue
		}
		if !((character >= '0' && character <= '9') || (character >= 'a' && character <= 'f') || (character >= 'A' && character <= 'F')) {
			return false
		}
	}
	return true
}
func capString(value string, maximum int) string {
	if maximum < 0 || len(value) <= maximum {
		return value
	}
	end := maximum
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end]
}
