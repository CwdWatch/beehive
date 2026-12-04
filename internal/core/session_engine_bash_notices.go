package core

// KernelNotice is a durable custom row admitted as steering input.
type KernelNotice struct {
	Row          interface{}
	PreviewLabel string
}

// BashCompletionNotice creates the completion row with its runtime timestamp.
func BashCompletionNotice(pid uint32, command string, exitCode int64, row interface{}) KernelNotice {
	return KernelNotice{Row: row, PreviewLabel: "bash.completed"}
}

// BashConsumedNotice identifies a result consumed before notice delivery.
type BashConsumedNotice struct {
	PID     uint32
	Command string
}

// KernelNoticeSink admits one kernel notice.
type KernelNoticeSink func(KernelNotice)

// BashConsumedSink withdraws a notice that was already consumed.
type BashConsumedSink func(BashConsumedNotice)

// BashNoticeWake wakes an idle in-process runner.
type BashNoticeWake func()
