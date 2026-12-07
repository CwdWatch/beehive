package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type KernelReadyGate func() <-chan struct{}
type RestoreCallback func(*RestoreResult)
type UnavailableSkillsCallback func([]SkillImportError)
type KernelBootstrapOutcome uint8

const (
	KernelBootstrapReady KernelBootstrapOutcome = iota
	KernelBootstrapError
)

type KernelBootstrapStats struct {
	Cold       bool
	Outcome    KernelBootstrapOutcome
	DurationMS uint64
}
type KernelBootstrapResultHandler func(KernelBootstrapStats)

type KernelProvisionerOptions struct {
	SessionID               string
	Handlers                HostRequestHandlers
	PythonSkills            []KernelPythonSkill
	CWD                     string
	AgentDir                string
	ShellPath               *string
	CommandPrefix           *string
	WebsearchEnv            map[string]string
	SessionArtifactDir      *string
	CellTimeoutMS           *uint64
	OnRestore               RestoreCallback
	OnBackgroundWorkSettled BackgroundWorkSettledCallback
	OnUnavailableSkills     UnavailableSkillsCallback
	OnBootstrapResult       KernelBootstrapResultHandler
	KernelReadyGate         *KernelReadyGate
}
type IpythonKernelProvisionerOptions struct {
	Python                  *string
	CellTimeoutMS           *uint64
	Env                     map[string]string
	CommandPrefix           *string
	ShellPath               *string
	SessionID               *string
	HostHandlers            HostRequestHandlers
	PythonSkills            []KernelPythonSkill
	SnapshotDir             *string
	ReadyGate               KernelReadyGate
	OnRestore               RestoreCallback
	OnBackgroundWorkSettled BackgroundWorkSettledCallback
	OnUnavailableSkills     UnavailableSkillsCallback
	OnBootstrapResult       KernelBootstrapResultHandler
}
type IpythonKernelProvisioner struct {
	cwd           string
	options       IpythonKernelProvisionerOptions
	state         *provisionerState
	disposeSignal *AbortSignal
	notices       sync.Mutex
	stopMu        sync.Mutex
}

func NewIpythonKernelProvisioner(options KernelProvisionerOptions) *IpythonKernelProvisioner {
	var readyGate KernelReadyGate
	if options.KernelReadyGate != nil {
		readyGate = *options.KernelReadyGate
	}
	sessionID := options.SessionID
	env := map[string]string{
		"BEEHIVE_CODING_AGENT_DIR": options.AgentDir,
		"RLM_SESSION_ID":           "",
	}
	for key, value := range options.WebsearchEnv {
		env[key] = value
	}
	if options.SessionArtifactDir != nil {
		artifactDir := *options.SessionArtifactDir
		sessionArtifactID := filepath.Base(artifactDir)
		if sessionArtifactID != "." && sessionArtifactID != string(filepath.Separator) {
			env["RLM_SESSION_ID"] = sessionArtifactID
		}
		env["RLM_SESSION_DIR"] = artifactDir
		if harnessDir := GetLocalHarnessStateDir(artifactDir); harnessDir != "" {
			env["RLM_HARNESS_STATE_DIR"] = harnessDir
		}
	}
	internal := IpythonKernelProvisionerOptions{CellTimeoutMS: options.CellTimeoutMS, Env: env, CommandPrefix: options.CommandPrefix, ShellPath: options.ShellPath, SessionID: &sessionID, HostHandlers: options.Handlers, PythonSkills: options.PythonSkills, SnapshotDir: options.SessionArtifactDir, ReadyGate: readyGate, OnRestore: options.OnRestore, OnBackgroundWorkSettled: options.OnBackgroundWorkSettled, OnUnavailableSkills: options.OnUnavailableSkills, OnBootstrapResult: options.OnBootstrapResult}
	return &IpythonKernelProvisioner{cwd: options.CWD, options: internal, state: &provisionerState{pendingBoots: make(map[*provisionerBoot]struct{})}, disposeSignal: NewAbortSignal()}
}
func (p *IpythonKernelProvisioner) Manager() *ReplKernelManager {
	p.state.mu.Lock()
	defer p.state.mu.Unlock()
	if p.state.boot != nil || p.state.stopGate != nil {
		return nil
	}
	if p.state.manager != nil && !p.state.manager.isDefunct() {
		return p.state.manager
	}
	return nil
}
func (p *IpythonKernelProvisioner) CellTimeoutMS() *uint64 { return p.options.CellTimeoutMS }
func (p *IpythonKernelProvisioner) LastRestore() *RestoreResult {
	p.state.mu.Lock()
	defer p.state.mu.Unlock()
	if p.state.lastRestore == nil {
		return nil
	}
	v := *p.state.lastRestore
	return &v
}
func (p *IpythonKernelProvisioner) HasRunningKernel() bool {
	m := p.Manager()
	return m != nil && m.isRunning()
}
func (p *IpythonKernelProvisioner) Prewarm() { go func() { _, _ = p.Ensure(nil, nil) }() }
func (p *IpythonKernelProvisioner) Ensure(progress KernelBootstrapProgressHandler, signal *AbortSignal) (*ReplKernelManager, error) {
	if signal != nil && signal.IsAborted() {
		return nil, fmt.Errorf("Python execution aborted")
	}
	s := p.state
	s.mu.Lock()
	if s.disposed {
		s.mu.Unlock()
		return nil, fmt.Errorf("Kernel provisioner disposed")
	}
	boot := s.boot
	if boot == nil && s.manager != nil && !s.manager.isDefunct() && s.stopGate == nil {
		m := s.manager
		s.mu.Unlock()
		return m, nil
	}
	if boot == nil {
		s.generation++
		boot = &provisionerBoot{generation: s.generation, gate: s.stopGate, done: make(chan struct{}), cancel: NewAbortSignal(), progress: progress}
		s.boot = boot
		if s.pendingBoots == nil {
			s.pendingBoots = make(map[*provisionerBoot]struct{})
		}
		s.pendingBoots[boot] = struct{}{}
		go p.runBoot(boot)
	} else if progress != nil {
		boot.listeners = append(boot.listeners, progress)
	}
	last := boot.lastMessage
	s.mu.Unlock()
	if progress != nil && last != "" {
		progress(last)
	}
	if waitAbort(signal, boot.done) {
		return nil, fmt.Errorf("Python execution aborted")
	}
	if signal != nil && signal.IsAborted() {
		return nil, fmt.Errorf("Python execution aborted")
	}
	if boot.err != nil {
		return nil, fmt.Errorf("kernel startup failed: %w", boot.err)
	}
	if boot.manager == nil {
		return nil, fmt.Errorf("kernel startup failed")
	}
	return boot.manager, nil
}
func (p *IpythonKernelProvisioner) emit(boot *provisionerBoot, message string) {
	p.state.mu.Lock()
	if p.state.boot != boot || p.state.generation != boot.generation {
		p.state.mu.Unlock()
		return
	}
	boot.lastMessage = message
	listeners := append([]KernelBootstrapProgressHandler(nil), boot.listeners...)
	if boot.progress != nil {
		listeners = append(listeners, boot.progress)
	}
	p.state.mu.Unlock()
	for _, fn := range listeners {
		fn(message)
	}
}
func (p *IpythonKernelProvisioner) runBoot(boot *provisionerBoot) {
	started := time.Now()
	if boot.gate != nil {
		select {
		case <-boot.gate:
		default:
			p.emit(boot, "Waiting for the previous kernel to stop...")
			<-boot.gate
		}
	}
	cold := true
	if p.options.SnapshotDir != nil {
		cold = !fileExists(SnapshotPathIn(*p.options.SnapshotDir))
	}
	var manager *ReplKernelManager
	var err error
	retries := startupRetries()
	budget := startupBudget()
	backoff := [...]time.Duration{250 * time.Millisecond, time.Second, 2500 * time.Millisecond, 5 * time.Second}
	for attempt := uint32(0); attempt <= retries; attempt++ {
		manager, err = p.startKernel(boot)
		if err == nil || !startupRetryable(err) || attempt == retries || time.Since(started) > budget || !p.bootLive(boot) {
			break
		}
		delay := backoff[min(int(attempt), len(backoff)-1)]
		p.emit(boot, fmt.Sprintf("Kernel start failed; retrying in %dms…", delay.Milliseconds()))
		select {
		case <-time.After(delay):
		case <-p.disposeSignal.Cancelled():
			break
		}
	}
	startupErr := err
	startupDuration := time.Since(started)
	p.state.mu.Lock()
	settlement := p.state.settleBootPublication(boot, manager, err)
	p.state.mu.Unlock()
	if settlement.shutdownManager != nil {
		_, _ = settlement.shutdownManager.shutdown(KernelShutdownOptions{Snapshot: settlement.snapshot, DrainHostRequests: true})
	}
	if settlement.killManager != nil {
		settlement.killManager.kill()
	}
	err = settlement.err
	if err != nil {
		err = fmt.Errorf("kernel startup failed after %dms: %w", startupDuration.Milliseconds(), err)
	}
	p.state.mu.Lock()
	boot.err = err
	delete(p.state.pendingBoots, boot)
	if p.state.boot == boot {
		p.state.boot = nil
	}
	close(boot.done)
	p.state.mu.Unlock()
	if p.options.OnBootstrapResult != nil {
		out := KernelBootstrapError
		if startupErr == nil {
			out = KernelBootstrapReady
		}
		p.options.OnBootstrapResult(KernelBootstrapStats{Cold: cold, Outcome: out, DurationMS: uint64(startupDuration.Milliseconds())})
	}
}
func (p *IpythonKernelProvisioner) bootLive(boot *provisionerBoot) bool {
	p.state.mu.Lock()
	defer p.state.mu.Unlock()
	return p.state.boot == boot && p.state.generation == boot.generation && !p.state.disposed && !boot.cancel.IsAborted() && !p.disposeSignal.IsAborted()
}
func (p *IpythonKernelProvisioner) startKernel(boot *provisionerBoot) (*ReplKernelManager, error) {
	if p.options.ReadyGate != nil {
		if ch := p.options.ReadyGate(); ch != nil {
			select {
			case <-ch:
			case <-p.disposeSignal.Cancelled():
				return nil, fmt.Errorf("Kernel provisioner disposed")
			case <-boot.cancel.Cancelled():
				return nil, fmt.Errorf("Kernel provisioner killed")
			}
		}
	}
	if p.disposeSignal.IsAborted() || boot.cancel.IsAborted() {
		if p.disposeSignal.IsAborted() {
			return nil, fmt.Errorf("Kernel provisioner disposed before start")
		}
		return nil, fmt.Errorf("Kernel provisioner killed before start")
	}
	env := map[string]string{}
	for k, v := range p.options.Env {
		env[k] = v
	}
	if p.options.ShellPath != nil {
		env["BEEHIVE_BASH_SHELL"] = *p.options.ShellPath
	}
	if p.options.CommandPrefix != nil {
		env["BEEHIVE_BASH_COMMAND_PREFIX"] = *p.options.CommandPrefix
	}
	_, bashNoticesWired := p.options.HostHandlers.Get(BASH_COMPLETED_REQUEST_TYPE)
	bootstrap := BuildRlmBootstrapCode(p.options.PythonSkills, bashNoticesWired)
	snapshot := (*KernelSnapshotConfig)(nil)
	stderr := (*string)(nil)
	if p.options.SnapshotDir != nil {
		dir := *p.options.SnapshotDir
		snapshot = &KernelSnapshotConfig{Path: SnapshotPathIn(dir), ManifestPath: ManifestPathIn(dir)}
		path := filepath.Join(dir, "kernel-stderr.log")
		stderr = &path
	}
	cwd := p.cwd
	opts := KernelManagerOptions{Python: p.options.Python, Cwd: &cwd, Env: env, SessionID: p.options.SessionID, HostHandlers: p.options.HostHandlers, PythonSkills: p.options.PythonSkills, OnBackgroundWorkSettled: p.options.OnBackgroundWorkSettled, Snapshot: snapshot, BootstrapCode: &bootstrap, StderrLogPath: stderr}
	m := NewReplKernelManager(opts)
	signal := mergeSignals(boot.cancel, p.disposeSignal)
	p.emit(boot, "Starting Python kernel...")
	if !acquireKernelBootPermit(signal) {
		p.shutdownFailedBoot(m, boot)
		return nil, fmt.Errorf("Kernel provisioner killed before start")
	}
	startErr := m.start(KernelStartOptions{Signal: signal, waitForOwner: true, OnBootstrapProgress: func(message string) { p.emit(boot, message) }})
	releaseKernelBootPermit()
	if err := startErr; err != nil {
		p.shutdownFailedBoot(m, boot)
		tail := m.kernelStderr()
		runes := []rune(tail)
		if len(runes) > 2048 {
			tail = string(runes[len(runes)-2048:])
		}
		if strings.TrimSpace(tail) != "" {
			return nil, fmt.Errorf("%w; kernel stderr tail:\n%s", err, tail)
		}
		return nil, err
	}
	var restore *RestoreResult
	snapshotExists := snapshot != nil && fileExists(snapshot.Path)
	if snapshot != nil {
		p.emit(boot, "Restoring Python state...")
		restore = m.restoreState()

	}
	p.emit(boot, "Preparing Python runtime...")
	timeout := BOOTSTRAP_EXECUTION_TIMEOUT_MS
	result, err := m.executeBounded(bootstrap, ExecuteOptions{Signal: signal}, &timeout)
	if err != nil {
		p.shutdownFailedBoot(m, boot)
		return nil, err
	}
	if result.Status != ExecuteStatusOK {
		err := bootstrapFailure(result, p.disposeSignal.IsAborted())
		p.shutdownFailedBoot(m, boot)
		return nil, err
	}
	if snapshotExists {
		m.markRestoredNamespaceFresh()
	}
	if unavailable := ParseUnavailablePythonSkills(result.Stdout); len(unavailable) > 0 && p.options.OnUnavailableSkills != nil && p.bootLive(boot) {
		p.notices.Lock()
		if p.bootLive(boot) {
			p.options.OnUnavailableSkills(unavailable)
		}
		p.notices.Unlock()
	}
	p.publishBootRestore(boot, snapshotExists, restore)
	return m, nil
}

func bootstrapFailure(result ExecuteResult, disposed bool) error {
	InvalidateRuntimeProbeCache()
	details := []string{}
	if result.Stderr != "" {
		details = append(details, result.Stderr)
	}
	if result.Error != nil {
		traceback := strings.Join(result.Error.Traceback, "\n")
		if traceback != "" {
			details = append(details, traceback)
		}
	}
	if result.Status == ExecuteStatusAborted && !disposed {
		return fmt.Errorf("Failed to initialize rlm runtime in the Python kernel: the runtime bootstrap did not finish within %dms:\n%s", BOOTSTRAP_EXECUTION_TIMEOUT_MS, strings.Join(details, "\n"))
	}
	return fmt.Errorf("Failed to initialize rlm runtime in the Python kernel:\n%s", strings.Join(details, "\n"))
}

// publishBootRestore reports the outcome only after a successful bootstrap.
func (p *IpythonKernelProvisioner) publishBootRestore(boot *provisionerBoot, snapshotExists bool, restore *RestoreResult) {
	if !snapshotExists {
		return
	}
	if restore == nil {
		restore = new(NewRestoreResult(""))
	}
	p.notices.Lock()
	defer p.notices.Unlock()
	p.state.mu.Lock()
	if p.state.boot != boot || p.state.generation != boot.generation || p.state.disposed || boot.cancel.IsAborted() || p.disposeSignal.IsAborted() {
		p.state.mu.Unlock()
		return
	}
	copy := *restore
	p.state.lastRestore = &copy
	p.state.mu.Unlock()
	if p.options.OnRestore != nil {
		p.options.OnRestore(restore)
	}
}
func (p *IpythonKernelProvisioner) PruneOversizedVariables() []string {
	m := p.Manager()
	if m == nil {
		return nil
	}
	r := m.pruneOversizedVariables()
	if r == nil || r.Pruned == nil {
		return nil
	}
	return *r.Pruned
}
func (p *IpythonKernelProvisioner) ListNamespaceNames(signal *AbortSignal) ([]string, bool) {
	m := p.Manager()
	if m == nil {
		return nil, false
	}
	return m.listNamespaceNames(signal)
}
func (p *IpythonKernelProvisioner) StopKernel(options *KernelShutdownOptions) {
	p.stopMu.Lock()
	defer p.stopMu.Unlock()
	s := p.state
	s.mu.Lock()
	if s.stopGate != nil {
		gate := s.stopGate
		s.mu.Unlock()
		<-gate
		return
	}
	gate := make(chan struct{})
	s.stopGate = gate
	boot := s.boot
	s.mu.Unlock()
	if boot != nil {
		<-boot.done
	}
	s.mu.Lock()
	m := s.manager
	s.manager = nil
	s.mu.Unlock()
	if m != nil {
		snapshot := true
		if options != nil {
			snapshot = options.Snapshot
		}
		_, _ = m.shutdown(KernelShutdownOptions{Snapshot: snapshot, DrainHostRequests: true})
	}
	s.mu.Lock()
	if s.stopGate == gate {
		s.stopGate = nil
		close(gate)
	}
	s.mu.Unlock()
}

func (p *IpythonKernelProvisioner) Dispose(options *KernelShutdownOptions) {
	s := p.state
	s.mu.Lock()
	s.disposed = true
	s.disposeSnapshot = options == nil || options.Snapshot
	boots := make([]*provisionerBoot, 0, len(s.pendingBoots))
	for boot := range s.pendingBoots {
		boot.cancel.Abort()
		boots = append(boots, boot)
	}
	s.mu.Unlock()
	p.notices.Lock()
	p.disposeSignal.Abort()
	p.notices.Unlock()
	for _, boot := range boots {
		<-boot.done
	}
	s.mu.Lock()
	m := s.manager
	s.manager = nil
	s.mu.Unlock()
	if m != nil {
		snapshot := true
		if options != nil {
			snapshot = options.Snapshot
		}
		_, _ = m.shutdown(KernelShutdownOptions{Snapshot: snapshot, DrainHostRequests: true})
	}
}

func (p *IpythonKernelProvisioner) Kill() { p.killOwnedKernel() }
func (p *IpythonKernelProvisioner) KillAndWait() {
	for _, boot := range p.killOwnedKernel() {
		<-boot.done
	}
}
func (p *IpythonKernelProvisioner) killOwnedKernel() []*provisionerBoot {
	p.notices.Lock()
	s := p.state
	s.mu.Lock()
	if s.boot != nil {
		s.boot.cancel.Abort()
		s.boot.listeners = nil
		s.boot.lastMessage = ""
		s.generation++
		s.boot = nil
	}
	boots := make([]*provisionerBoot, 0, len(s.pendingBoots))
	for boot := range s.pendingBoots {
		boots = append(boots, boot)
	}
	m := s.manager
	s.manager = nil
	s.mu.Unlock()
	p.notices.Unlock()
	if m != nil {
		m.kill()
	}
	return boots
}

func (p *IpythonKernelProvisioner) shutdownFailedBoot(m *ReplKernelManager, boot *provisionerBoot) {
	s := p.state
	s.mu.Lock()
	snapshot := s.failedBootSnapshot(boot)
	s.mu.Unlock()
	_, _ = m.shutdown(KernelShutdownOptions{Snapshot: snapshot, DrainHostRequests: true})
}
func startupRetries() uint32 {
	raw, ok := os.LookupEnv("BEEHIVE_KERNEL_STARTUP_RETRIES")
	if !ok {
		return 1
	}
	v, e := strconv.ParseUint(strings.TrimSpace(raw), 10, 32)
	if e != nil {
		return 1
	}
	if v > 5 {
		v = 5
	}
	return uint32(v)
}
func startupBudget() time.Duration {
	raw, ok := os.LookupEnv("BEEHIVE_KERNEL_STARTUP_BUDGET_MS")
	if !ok {
		return 90 * time.Second
	}
	v, e := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if e != nil || v == 0 {
		return 90 * time.Second
	}
	return time.Duration(v) * time.Millisecond
}
func startupRetryable(err error) bool {
	if err == nil {
		return false
	}
	for _, fatal := range []string{"provisioner disposed", "provisioner killed", "aborted", "Failed to set up the Python kernel runtime", "BEEHIVE_KERNEL_PYTHON points to a Python", "Failed to initialize rlm runtime", "Update beehive-runtime in the kernel Python", "Kernel start superseded", "Kernel was disposed during startup"} {
		if strings.Contains(err.Error(), fatal) {
			return false
		}
	}
	return true
}
func fileExists(path string) bool { _, err := os.Stat(path); return err == nil }
