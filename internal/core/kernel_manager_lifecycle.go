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
	start              *starting
	shutdownGeneration uint64
}
type starting struct {
	start         *MemoSlot
	readyTx       chan ProtocolReadyResult
	protocolError *string
}
type ProtocolReadyResult struct {
	protocol int64
	err      error
}
type KernelLifecycle struct {
	currentState    Lifecycle
	generationValue uint64
}

func NewKernelLifecycle() *KernelLifecycle {
	return &KernelLifecycle{currentState: Lifecycle{kind: lifecycleIdle}}
}
func lifecycleStartingWith(start *MemoSlot) Lifecycle {
	return Lifecycle{kind: lifecycleStarting, start: &starting{start: start}}
}
func (k *KernelLifecycle) transition(to Lifecycle) {
	if to.kind == lifecycleStarting {
		k.generationValue++
	}
	k.currentState = to
}
func (k *KernelLifecycle) invalidateStarts()   { k.generationValue++ }
func (k *KernelLifecycle) current() *Lifecycle { return &k.currentState }
func (k *KernelLifecycle) generation() uint64  { return k.generationValue }
func (k *KernelLifecycle) isRunning() bool     { return k.currentState.kind == lifecycleRunning }
func (k *KernelLifecycle) isShutDown() bool {
	switch k.currentState.kind {
	case lifecycleShuttingDown, lifecycleDiscarding, lifecycleDefunct:
		return true
	case lifecycleIdle, lifecycleStarting, lifecycleRunning:
		return false
	}
	return false
}
func (k *KernelLifecycle) startingMut() *starting {
	if k.currentState.kind == lifecycleStarting {
		return k.currentState.start
	}
	return nil
}
func (k *KernelLifecycle) gracefulShutdownInFlight() bool {
	return k.currentState.kind == lifecycleShuttingDown && k.currentState.shutdownGeneration == k.generationValue
}
func lifecycleRunningValue() Lifecycle { return Lifecycle{kind: lifecycleRunning} }
func lifecycleIdleValue() Lifecycle    { return Lifecycle{kind: lifecycleIdle} }
func lifecycleShuttingDownValue(generation uint64) Lifecycle {
	return Lifecycle{kind: lifecycleShuttingDown, shutdownGeneration: generation}
}
func lifecycleDiscardingValue() Lifecycle { return Lifecycle{kind: lifecycleDiscarding} }
func lifecycleDefunctValue() Lifecycle    { return Lifecycle{kind: lifecycleDefunct} }

func lifecycleShuttingDownWith(generation uint64) Lifecycle {
	return Lifecycle{kind: lifecycleShuttingDown, shutdownGeneration: generation}
}
