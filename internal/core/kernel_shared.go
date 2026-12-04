package core

const DefaultMaxOutputChars = 65536
const HostRequestShutdownTimeoutMS uint64 = 5000
const KernelShutdownTimeoutMS uint64 = 5000
const DefaultSnapshotDebounceMS uint64 = 1500
const SnapshotExecutionTimeoutMS uint64 = 5000
const RestoreExecutionTimeoutMS uint64 = 30000
const BootstrapExecutionTimeoutMS uint64 = 30000
const KernelAbortGraceMS uint64 = 1000
const KernelBusyReuseWaitMS uint64 = 5000
const KernelBusyInterruptIntervalMS uint64 = 500
const MaxLateSentAgentMessageHandlers = 256
const KernelBusyAfterInterruptMessage = "The Python kernel is still running the previously interrupted cell. Wait and try again, or kill the kernel to start fresh."
const MaxBackgroundOutputChars = 64 * 1024
const MaxKernelStderrChars = 8 * 1024

var FactoryActivityActions = [...]string{"graph", "status", "watch", "run", "stop", "resume"}

const FactoryWatchTimeoutMSCap uint64 = 60000
const FactorySettleTimeoutMS uint64 = 5000
const MaxKernelStderrLogBytes uint64 = 5 * 1024 * 1024
const KernelStderrLogBudgetMarker = "[stderr log budget exhausted]\n"
const MaxAttachmentDataChars = 10000000
const DiffDisplayMIME = "application/vnd.beehive.diff+json"
const AttachmentDisplayMIME = "application/vnd.beehive.attachment+json"
const AgentMessageDisplayMIME = "application/vnd.beehive.agent-message+json"
const BashActivityDisplayMIME = "application/vnd.beehive.bash-activity+json"
const BashCommandDisplayMIME = "application/vnd.beehive.bash-command+json"
const TranscriptReadDisplayMIME = "application/vnd.beehive.transcript-read+json"
const BashCompletedRequestType = "bash.completed"
const EndTurnRequestType = "rlm.end_turn"
const ExecuteStatusOK = "ok"
const ExecuteStatusError = "error"
const ExecuteStatusAborted = "aborted"

type ExecuteStatus uint8

const (
	ExecuteOK ExecuteStatus = iota
	ExecuteError
	ExecuteAborted
)

func (s ExecuteStatus) String() string {
	switch s {
	case ExecuteOK:
		return ExecuteStatusOK
	case ExecuteError:
		return ExecuteStatusError
	case ExecuteAborted:
		return ExecuteStatusAborted
	}
	return ""
}

type StreamName uint8

const (
	StreamStdout StreamName = iota
	StreamStderr
)

type StreamCallback func(string, StreamName)
type BackgroundWorkSettledCallback func()
