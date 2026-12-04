package core

import "github.com/csmoke66/beehive/internal/agent"

type RetryStartReason struct {
	Quick       bool
	BackupModel string
}
type AutoRetryEvent struct {
	Kind          string
	Attempt       uint32
	MaxAttempts   uint32
	DelayMS       uint64
	ErrorMessage  string
	Reason        RetryStartReason
	Aborted       bool
	Success       bool
	FinalError    *string
	RestoredModel *string
}
type AuthRecovery struct {
	Retry   bool
	EndTurn string
}
type AuthRecoveryFuture func() <-chan AuthRecovery
type AuthRecoveryCallback func(*agent.AssistantMessage) AuthRecoveryFuture
