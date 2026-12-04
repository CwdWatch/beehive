package core

const (
	COMPACTION_SUMMARY_PREFIX           = "[compaction-summary]\n\nThe conversation history before this point was compacted into the following summary.\nThe retained messages below are authoritative; this summary may lag behind them.\nBackground work may have progressed during compaction; treat resource statuses as last-observed and refresh them before relying on them.\n\n<summary>\n"
	COMPACTION_SUMMARY_SUFFIX           = "\n</summary>"
	BRANCH_SUMMARY_PREFIX               = "[branch-summary]\n\nThe following is a summary of a branch that this conversation came back from:\n\n<summary>\n"
	BRANCH_SUMMARY_SUFFIX               = "\n</summary>"
	HARNESS_DIGEST_PREFIX               = "[harness-digest]\n\nThe persistent memories produced across this session so far:\n\n<harness_state>\n"
	HARNESS_DIGEST_SUFFIX               = "\n</harness_state>"
	COMPACTION_OUTCOME_CUSTOM_TYPE      = "compaction_outcome"
	REFINEMENT_OUTCOME_CUSTOM_TYPE      = "refinement_outcome"
	REFINEMENT_NOTICE_CUSTOM_TYPE       = "refinement_notice"
	PROVIDER_RETRY_OUTCOME_CUSTOM_TYPE  = "provider_retry_outcome"
	MCP_CONNECTION_OUTCOME_CUSTOM_TYPE  = "mcp_connection_outcome"
	HEARTBEAT_PROMPT_CUSTOM_TYPE        = "heartbeat_prompt"
	ASYNC_BASH_COMPLETION_CUSTOM_TYPE   = "async_bash_completion"
	SESSION_RENAMED_CUSTOM_TYPE         = "session_renamed"
	ASYNC_BASH_COMPLETION_PREVIEW_LABEL = "Background command finished"
	FACTORY_PROGRESS_NOTICE_CUSTOM_TYPE = "factory_progress_notice"
	FACTORY_PROGRESS_PREVIEW_LABEL      = "Factory progress"
	HEARTBEAT_PROMPT_PREVIEW_LABEL      = "Heartbeat prompt"
	RELEASED_TOOL_OUTPUT_PLACEHOLDER    = "[tool output released]"
)
