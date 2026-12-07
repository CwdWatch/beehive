package core

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const protocolReadyTimeout = 30 * time.Second
const maxProtocolLineBytes = 32 * 1024 * 1024

type protocolFrameWriter struct {
	mu     sync.Mutex
	writer io.WriteCloser
}

func (w *protocolFrameWriter) write(frame []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := w.writer.Write(append(frame, '\n')); err != nil {
		return err
	}
	return nil
}

func kernelSpawnEnv(options map[string]string) map[string]string {
	env := InheritedPythonEnv()
	for key, value := range options {
		env[key] = value
	}
	env["BEEHIVE_KERNEL_OWNER_PID"] = strconv.Itoa(os.Getpid())
	SanitizePythonEnv(env)
	return env
}

func (i *Inner) doStart(options KernelStartOptions) error {
	add(i)
	generation := i.currentGeneration()
	python, err := i.resolveKernelPython(options)
	if err != nil {
		stale := i.startStale(generation)
		if !stale {
			remove(i)
		}
		i.guardedMu.Lock()
		if !stale && i.guarded.lifecycle.generation() == generation && i.guarded.lifecycle.startingMut() != nil {
			i.guarded.lifecycle.transition(lifecycleIdleValue())
		}
		i.guardedMu.Unlock()
		return err
	}
	if options.Signal != nil && options.Signal.IsAborted() {
		return fmt.Errorf("Kernel startup aborted")
	}
	i.guardedMu.Lock()
	stale := i.guarded.lifecycle.generation() != generation
	disposed := i.guarded.lifecycle.isShutDown()
	i.guardedMu.Unlock()
	if stale || disposed {
		if !stale {
			remove(i)
		}
		return fmt.Errorf("Kernel was disposed during startup")
	}
	if strings.TrimSpace(*python) == "" {
		remove(i)
		return fmt.Errorf("kernel Python executable is empty")
	}
	cmd := exec.Command(*python, "-P", "-s", "-m", "rlm.repl")
	SetNoWindow(cmd)
	if i.options.Cwd != nil {
		cmd.Dir = *i.options.Cwd
	}
	env := kernelSpawnEnv(i.options.Env)
	if runtime.GOOS == "windows" {
		env["PYTHONUTF8"] = "1"
	}
	cmd.Env = mapToEnv(env)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		remove(i)
		return err
	}
	stdout, stdoutWriter, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		remove(i)
		return err
	}
	stderr, stderrWriter, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stdoutWriter.Close()
		remove(i)
		return err
	}
	cmd.Stdout = stdoutWriter
	cmd.Stderr = stderrWriter
	if err = cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stdoutWriter.Close()
		_ = stderr.Close()
		_ = stderrWriter.Close()
		i.recordKernelSpawnFailure(generation, err)
		return fmt.Errorf("failed to spawn kernel python %s: %w", *python, err)
	}
	_ = stdoutWriter.Close()
	_ = stderrWriter.Close()
	child := &ChildHandle{cmd: cmd, stdin: stdin, pid: cmd.Process.Pid, generation: generation,
		exited: make(chan error, 1), exit: make(chan struct{}), stderrDone: make(chan struct{})}
	ready := i.publishStartingChild(child)
	if ready == nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("kernel start superseded")
	}
	go i.readProtocol(stdout, generation, ready)
	log := i.openStderrLog()
	go i.readStderr(stderr, generation, child, log)
	go i.watchChild(child)
	timer := time.NewTimer(protocolReadyTimeout)
	defer timer.Stop()
	var cancelled <-chan struct{}
	if options.Signal != nil {
		cancelled = options.Signal.Cancelled()
	}
	select {
	case <-cancelled:
		return i.failStart(child, fmt.Errorf("Kernel startup aborted"))
	case result := <-ready:
		if result.err != nil {
			return i.failStart(child, result.err)
		}
		if result.protocol != int64(REPLProtocolVersion) {
			InvalidateRuntimeProbeCache()
			return i.failStart(child, fmt.Errorf("Kernel runtime speaks protocol %d, expected %d. Update beehive-runtime in the kernel Python (BEEHIVE_KERNEL_PYTHON) to match this beehive.", result.protocol, REPLProtocolVersion))
		}
		if i.startStale(generation) {
			return fmt.Errorf("kernel start superseded")
		}
		i.guardedMu.Lock()
		starting := i.guarded.lifecycle.startingMut()
		if i.guarded.lifecycle.generation() != generation || starting == nil {
			i.guardedMu.Unlock()
			return fmt.Errorf("Kernel was disposed during startup")
		}
		if starting.protocolError != nil {
			err := fmt.Errorf("%s", *starting.protocolError)
			i.guardedMu.Unlock()
			return i.failStart(child, err)
		}
		i.guarded.lifecycle.transition(lifecycleRunningValue())
		i.guardedMu.Unlock()
		return nil
	case <-child.exited:
		InvalidateRuntimeProbeCache()
		select {
		case <-child.stderrDone:
		case <-timer.C:
		}
		detail := i.stderrTail(1024)
		if detail == "" {
			detail = "(empty)"
		}
		return i.failStart(child, fmt.Errorf("Kernel exited before ready. stderr:\n%s", detail))
	case <-timer.C:
		InvalidateRuntimeProbeCache()
		detail := i.stderrTail(1024)
		if detail == "" {
			detail = "(empty)"
		}
		return i.failStart(child, fmt.Errorf("Kernel did not become ready within %dms. stderr tail:\n%s", protocolReadyTimeout.Milliseconds(), detail))
	}
}

func (i *Inner) recordKernelSpawnFailure(generation uint64, err error) {
	i.guardedMu.Lock()
	defer i.guardedMu.Unlock()
	if i.guarded.lifecycle.generation() != generation || i.guarded.lifecycle.isShutDown() {
		return
	}
	InvalidateRuntimeProbeCache()
	i.appendDiagnostic("spawn error: " + err.Error())
	i.guarded.lifecycle.transition(lifecycleDefunctValue())
	i.guarded.lifecycle.invalidateStarts()
	// Start failed before publishing a child or a protocol writer.
	remove(i)
}

func (i *Inner) publishStartingChild(child *ChildHandle) chan ProtocolReadyResult {
	i.guardedMu.Lock()
	defer i.guardedMu.Unlock()
	if i.guarded.lifecycle.generation() != child.generation || i.guarded.lifecycle.isShutDown() {
		return nil
	}
	RecordOrphanProcessState(child.pid, true)
	i.childMu.Lock()
	i.child = child
	i.childMu.Unlock()
	writer := &protocolFrameWriter{writer: child.stdin}
	i.writeProtocolFrame = func(frame json.RawMessage) error { return writer.write(frame) }
	ready := make(chan ProtocolReadyResult, 1)
	if starting := i.guarded.lifecycle.startingMut(); starting != nil {
		starting.readyTx = ready
	}
	return ready
}

func (i *Inner) resolveKernelPython(options KernelStartOptions) (*string, error) {
	if options.Python != nil {
		return options.Python, nil
	}
	if i.options.Python != nil {
		return i.options.Python, nil
	}
	i.pythonMu.Lock()
	cached := i.resolvedPython
	i.pythonMu.Unlock()
	if cached != nil {
		return cached, nil
	}
	project := i.options.Cwd
	if project == nil {
		if cwd, err := os.Getwd(); err == nil {
			project = &cwd
		}
	}
	resolveOptions := EnsureKernelPythonOptions{PythonSkills: i.options.PythonSkills, OnProgress: options.OnBootstrapProgress}
	var resolved string
	var err error
	if project != nil {
		resolved, err = EnsureKernelPythonForProject(resolveOptions, *project)
	} else {
		resolved, err = EnsureKernelPython(resolveOptions)
	}
	if err != nil {
		return nil, err
	}
	i.pythonMu.Lock()
	if i.resolvedPython == nil {
		i.resolvedPython = &resolved
	}
	cached = i.resolvedPython
	i.pythonMu.Unlock()
	return cached, nil
}

func (i *Inner) failStart(child *ChildHandle, cause error) error {
	if i.startStale(child.generation) {
		return cause
	}
	canRetry := true
	i.guardedMu.Lock()
	canRetry = !i.guarded.lifecycle.isShutDown()
	i.guardedMu.Unlock()
	performed, _ := i.shutdown(KernelShutdownOptions{})
	if performed && canRetry {
		i.guardedMu.Lock()
		if i.guarded.lifecycle.current().kind == lifecycleDefunct {
			i.guarded.lifecycle.transition(lifecycleIdleValue())
		}
		i.guardedMu.Unlock()
	}
	return fmt.Errorf("kernel startup failed: %w", cause)
}

func processTerminationSignal(state *os.ProcessState) (int, bool) {
	if state == nil {
		return 0, false
	}
	status, ok := state.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return 0, false
	}
	return int(status.Signal()), true
}

func (i *Inner) watchChild(child *ChildHandle) {
	waitErr := child.cmd.Wait()
	child.exited <- waitErr
	close(child.exit)
	if i.startStale(child.generation) {
		return
	}
	i.guardedMu.Lock()
	wasLive, ownedElsewhere := false, false
	if i.guarded.lifecycle.gracefulShutdownInFlight() {
		ownedElsewhere = true
	} else {
		switch i.guarded.lifecycle.current().kind {
		case lifecycleDiscarding:
			ownedElsewhere = true
		case lifecycleIdle, lifecycleStarting, lifecycleRunning:
			wasLive = true
		case lifecycleShuttingDown, lifecycleDefunct:
		}
	}
	if !ownedElsewhere {
		i.guarded.lifecycle.transition(lifecycleDefunctValue())
	}
	i.guardedMu.Unlock()
	if wasLive {
		code := "null"
		signal := "null"
		if child.cmd.ProcessState != nil {
			if value := child.cmd.ProcessState.ExitCode(); value >= 0 {
				code = strconv.Itoa(value)
			}
			if value, ok := processTerminationSignal(child.cmd.ProcessState); ok {
				signal = strconv.Itoa(value)
			}
		}
		i.appendDiagnostic(fmt.Sprintf("unexpected exit code=%s signal=%s", code, signal))
	}
	remove(i)
	if !ownedElsewhere {
		i.cleanupResources(SignalTerm)
	}
}

func (i *Inner) stderrTail(limit int) string {
	text := i.kernelStderr()
	runes := []rune(text)
	if len(runes) > limit {
		runes = runes[len(runes)-limit:]
	}
	return string(runes)
}

func (i *Inner) readProtocol(reader io.Reader, generation uint64, ready chan<- ProtocolReadyResult) {
	if closer, ok := reader.(io.Closer); ok {
		defer closer.Close()
	}
	scanner := bufio.NewScanner(reader)
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if bytes.IndexByte(data, '\n') < 0 && atEOF {
			return len(data), nil, nil
		}
		return bufio.ScanLines(data, atEOF)
	})
	scanner.Buffer(make([]byte, 64*1024), maxProtocolLineBytes)
	for scanner.Scan() {
		line := scanner.Text()
		if !utf8.ValidString(line) {
			return
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		event, err := ParseEvent(line)
		if err != nil {
			i.failProtocolFrame(generation, err.Error())
			continue
		}
		if event.Kind == "ready" {
			select {
			case ready <- ProtocolReadyResult{protocol: event.Protocol}:
			default:
			}
			continue
		}
		i.handleEvent(event)
	}
	if err := scanner.Err(); err != nil {
		i.failProtocolFrame(generation, err.Error())
	}
}

type kernelStderrLog struct {
	file   *os.File
	budget uint64
}

func (i *Inner) openStderrLog() *kernelStderrLog {
	if i.options.StderrLogPath == nil {
		return nil
	}
	log, err := i.openStderrLogAt(*i.options.StderrLogPath)
	if err != nil {
		i.appendDiagnostic("cannot open kernel stderr log: " + err.Error())
		return nil
	}
	return log
}

func (i *Inner) openStderrLogAt(path string) (*kernelStderrLog, error) {
	if parent := filepath.Dir(path); parent != "." {
		if err := CreateDirAllPrivate(parent); err != nil {
			return nil, err
		}
	}
	var size uint64
	if info, err := os.Stat(path); err == nil {
		size = uint64(info.Size())
	}
	if size > MaxKernelStderrLogBytes {
		extension := filepath.Ext(path)
		old := strings.TrimSuffix(path, extension) + ".log.old"
		if err := RestrictFile(path); err != nil {
			i.appendDiagnostic("cannot rotate kernel stderr log: " + err.Error())
		} else {
			_ = os.Remove(old)
			if err := os.Rename(path, old); err != nil {
				i.appendDiagnostic("cannot rotate kernel stderr log: " + err.Error())
			} else {
				size = 0
			}
		}
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, PrivateFileMode)
	if err != nil {
		return nil, err
	}
	if err := RestrictOpenFile(file); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &kernelStderrLog{file: file, budget: MaxKernelStderrLogBytes - min(size, MaxKernelStderrLogBytes)}, nil
}

func (i *Inner) readStderr(reader io.Reader, generation uint64, child *ChildHandle, log *kernelStderrLog) {
	if closer, ok := reader.(io.Closer); ok {
		defer closer.Close()
	}
	defer close(child.stderrDone)
	if log != nil {
		defer log.file.Close()
	}
	buffer := make([]byte, 4096)
	for {
		n, err := reader.Read(buffer)
		if n > 0 {
			raw := buffer[:n]
			i.appendKernelStderrText(strings.ToValidUTF8(string(raw), "�"))
			if log != nil {
				if log.budget >= uint64(n) {
					_, _ = log.file.Write(raw)
					log.budget -= uint64(n)
				} else if log.budget > 0 {
					_, _ = log.file.Write([]byte(KernelStderrLogBudgetMarker))
					log.budget = 0
				}
			}
		}
		if err != nil {
			if err != io.EOF {
				i.appendDiagnostic("kernel stderr reader: " + err.Error())
			}
			break
		}
	}
	_ = generation
}
