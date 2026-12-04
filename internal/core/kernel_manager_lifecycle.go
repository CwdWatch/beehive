package core

type lifecycleKind uint8

const (
	lifecycleIdle lifecycleKind = iota
	lifecycleStarting
	lifecycleRunning
	lifecycleShuttingDown
	lifecycleDiscarding
	lifecycleDefunct
)

type Lifecycle struct {
	kind               lifecycleKind
	start              *Starting
	shutdownGeneration uint64
}
type Starting struct {
	Start         *MemoSlot
	Ready         chan ProtocolReadyResult
	ProtocolError string
}
type ProtocolReadyResult struct {
	Protocol int64
	Err      error
}
type KernelLifecycle struct {
	current    Lifecycle
	generation uint64
}

func NewKernelLifecycle() *KernelLifecycle {
	return &KernelLifecycle{current: Lifecycle{kind: lifecycleIdle}}
}
func StartingLifecycle(start *MemoSlot) Lifecycle {
	return Lifecycle{kind: lifecycleStarting, start: &Starting{Start: start}}
}
func (l *KernelLifecycle) Transition(to Lifecycle) {
	if to.kind == lifecycleStarting {
		l.generation++
	}
	l.current = to
}
func (l *KernelLifecycle) InvalidateStarts()   { l.generation++ }
func (l *KernelLifecycle) Current() *Lifecycle { return &l.current }
func (l *KernelLifecycle) Generation() uint64  { return l.generation }
func (l *KernelLifecycle) IsRunning() bool     { return l.current.kind == lifecycleRunning }
func (l *KernelLifecycle) IsShutdown() bool {
	switch l.current.kind {
	case lifecycleShuttingDown, lifecycleDiscarding, lifecycleDefunct:
		return true
	case lifecycleIdle, lifecycleStarting, lifecycleRunning:
		return false
	}
	return false
}
func (l *KernelLifecycle) StartingMut() *Starting {
	if l.current.kind == lifecycleStarting {
		return l.current.start
	}
	return nil
}
func (l *KernelLifecycle) GracefulShutdownInFlight() bool {
	return l.current.kind == lifecycleShuttingDown && l.current.shutdownGeneration == l.generation
}
func RunningLifecycle() Lifecycle { return Lifecycle{kind: lifecycleRunning} }
func IdleLifecycle() Lifecycle    { return Lifecycle{kind: lifecycleIdle} }
func ShuttingDownLifecycle(generation uint64) Lifecycle {
	return Lifecycle{kind: lifecycleShuttingDown, shutdownGeneration: generation}
}
func DiscardingLifecycle() Lifecycle { return Lifecycle{kind: lifecycleDiscarding} }
func DefunctLifecycle() Lifecycle    { return Lifecycle{kind: lifecycleDefunct} }
