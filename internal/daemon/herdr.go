package daemon

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/csmoke66/beehive/internal/types"
)

const (
	herdrSource              = "herdr:pi"
	herdrAgent               = "beehive"
	herdrIdleDebounceEnv     = "HERDR_PI_IDLE_DEBOUNCE_MS"
	herdrRetryGraceEnv       = "HERDR_PI_RETRY_GRACE_MS"
	herdrDefaultIdleDebounce = 250 * time.Millisecond
	herdrDefaultRetryGrace   = 2500 * time.Millisecond
	herdrSendTimeout         = 500 * time.Millisecond
	herdrTuningMaxMS         = uint64(2147483647)
	herdrReleaseTimeout      = 2 * time.Second
)

func FilterHerdrClientEnv(env map[string]string) map[string]string { return types.FilterClientEnv(env) }

func HerdrSocketTarget(socketPath string, windows bool) string {
	if !windows {
		return socketPath
	}
	lower := strings.ToLower(socketPath)
	if strings.HasPrefix(lower, `\\.\pipe\`) || strings.HasPrefix(lower, `\\?\pipe\`) {
		return socketPath
	}
	return `\\.\pipe\` + socketPath
}

type HerdrConfig struct {
	socketPath, paneID       string
	idleDebounce, retryGrace time.Duration
}

func HerdrConfigFromEnv(env map[string]string) (HerdrConfig, bool) {
	if env["HERDR_ENV"] != "1" {
		return HerdrConfig{}, false
	}
	socket, pane := strings.TrimSpace(env["HERDR_SOCKET_PATH"]), strings.TrimSpace(env["HERDR_PANE_ID"])
	if socket == "" || pane == "" {
		return HerdrConfig{}, false
	}
	return HerdrConfig{socketPath: socket, paneID: pane, idleDebounce: herdrDuration(env, herdrIdleDebounceEnv, uint64(herdrDefaultIdleDebounce/time.Millisecond)), retryGrace: herdrDuration(env, herdrRetryGraceEnv, uint64(herdrDefaultRetryGrace/time.Millisecond))}, true
}
func herdrDuration(env map[string]string, key string, fallback uint64) time.Duration {
	raw, ok := env[key]
	if !ok {
		return time.Duration(fallback) * time.Millisecond
	}
	ms, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return time.Duration(fallback) * time.Millisecond
	}
	if ms > herdrTuningMaxMS {
		ms = herdrTuningMaxMS
	}
	return time.Duration(ms) * time.Millisecond
}

type HerdrSessionRef struct{ Path, ID *string }

func NewHerdrSessionRef(path, id *string) HerdrSessionRef { return HerdrSessionRef{Path: path, ID: id} }

type herdrPaneState string

const (
	herdrWorking herdrPaneState = "working"
	herdrBlocked herdrPaneState = "blocked"
	herdrIdle    herdrPaneState = "idle"
)

type herdrPendingReport struct {
	state   herdrPaneState
	message *string
}
type herdrSignalKind uint8

const (
	herdrSessionStarted herdrSignalKind = iota
	herdrRunStarted
	herdrRunEnded
	herdrRetryStarted
	herdrRelease
	herdrShutdown
)

type herdrSignal struct {
	kind         herdrSignalKind
	active       bool
	ref          HerdrSessionRef
	errorMessage *string
	moreQueued   bool
	done         chan struct{}
}
type HerdrReporter struct {
	tx      chan herdrSignal
	stopped <-chan struct{}
}

var herdrReportSeq atomic.Uint64

func herdrNowMS1000() uint64 { return uint64(time.Now().UnixMilli()) * 1000 }
func herdrNextSeq() uint64 {
	floor := herdrNowMS1000()
	for {
		current := herdrReportSeq.Load()
		if current == 0 {
			if herdrReportSeq.CompareAndSwap(0, floor) {
				return floor
			}
			continue
		}
		next := current + 1
		if next < floor {
			next = floor
		}
		if herdrReportSeq.CompareAndSwap(current, next) {
			return next
		}
	}
}
func StartHerdrReporter(config HerdrConfig, sessionRef HerdrSessionRef, generation uint64, current *atomic.Uint64) HerdrReporter {
	tx := make(chan herdrSignal, 128)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		runHerdrReporter(config, sessionRef, generation, current, tx)
	}()
	return HerdrReporter{tx: tx, stopped: stopped}
}
func StartHerdrReporterFromEnv(env map[string]string, sessionRef HerdrSessionRef, generation uint64, current *atomic.Uint64) HerdrReporter {
	config, ok := HerdrConfigFromEnv(env)
	if !ok {
		return HerdrReporter{}
	}
	return StartHerdrReporter(config, sessionRef, generation, current)
}
func (r HerdrReporter) Enabled() bool { return r.tx != nil }
func (r HerdrReporter) send(signal herdrSignal) {
	if r.tx != nil {
		select {
		case r.tx <- signal:
		case <-r.stopped:
		}
	}
}
func (r HerdrReporter) SessionStarted(active bool, ref HerdrSessionRef) {
	r.send(herdrSignal{kind: herdrSessionStarted, active: active, ref: ref})
}
func (r HerdrReporter) RunStarted() { r.send(herdrSignal{kind: herdrRunStarted}) }
func (r HerdrReporter) RunEnded(err *string, moreQueued bool) {
	r.send(herdrSignal{kind: herdrRunEnded, errorMessage: err, moreQueued: moreQueued})
}
func (r HerdrReporter) RetryStarted() { r.send(herdrSignal{kind: herdrRetryStarted}) }
func (r HerdrReporter) Shutdown()     { r.send(herdrSignal{kind: herdrShutdown}) }
func (r HerdrReporter) Release() {
	if r.tx == nil {
		return
	}
	timer := time.NewTimer(herdrReleaseTimeout)
	defer timer.Stop()
	done := make(chan struct{})
	select {
	case r.tx <- herdrSignal{kind: herdrRelease, done: done}:
	case <-r.stopped:
		return
	case <-timer.C:
		return
	}
	select {
	case <-done:
	case <-r.stopped:
	case <-timer.C:
	}
}

type herdrReporterState struct {
	agentActive, retryHoldActive, failureBlocked bool
	failureMessage                               *string
	lastState                                    *herdrPaneState
	lastMessage                                  *string
	pending                                      *herdrPendingReport
	sessionRef                                   HerdrSessionRef
	idleDeadline, retryDeadline                  time.Time
	released                                     bool
}

func runHerdrReporter(config HerdrConfig, ref HerdrSessionRef, generation uint64, current *atomic.Uint64, signals <-chan herdrSignal) {
	state := herdrReporterState{sessionRef: ref}
	fenceHung := false
	stale := func() bool { return current != nil && current.Load() != generation }
	for !state.released {
		if stale() {
			return
		}
		var timer *time.Timer
		var timerC <-chan time.Time
		deadline := time.Time{}
		if !state.idleDeadline.IsZero() {
			deadline = state.idleDeadline
		}
		if !state.retryDeadline.IsZero() && (deadline.IsZero() || state.retryDeadline.Before(deadline)) {
			deadline = state.retryDeadline
		}
		if !deadline.IsZero() {
			wait := time.Until(deadline)
			if wait < 0 {
				wait = 0
			}
			timer = time.NewTimer(wait)
			timerC = timer.C
		}
		select {
		case sig := <-signals:
			if sig.kind == herdrShutdown {
				if timer != nil {
					timer.Stop()
				}
				return
			}
			if timer != nil {
				timer.Stop()
			}
			if stale() {
				if sig.kind == herdrRelease {
					close(sig.done)
				}
				return
			}
			if sig.kind == herdrRelease {
				releaseHerdrPane(&state, config, &fenceHung, sig.done)
				return
			}
			handleHerdrSignal(&state, sig, config)
		case <-timerC:
			now := time.Now()
			if !state.retryDeadline.IsZero() && !state.retryDeadline.After(now) {
				state.retryDeadline = time.Time{}
				state.retryHoldActive = false
				state.failureBlocked = true
				publishHerdr(&state)
			}
			if !state.idleDeadline.IsZero() && !state.idleDeadline.After(now) {
				state.idleDeadline = time.Time{}
				publishHerdr(&state)
			}
		}
		for !state.released && !stale() {
			if state.pending == nil {
				break
			}
			report := state.pending
			state.pending = nil
			target := HerdrSocketTarget(config.socketPath, runtime.GOOS == "windows")
			reached := false
			if !fenceHung {
				switch paneSocketAcceptable(target) {
				case fenceTimedOut:
					fenceHung = true
				case fenceAccepted:
					reached = sendHerdrRequest(target, herdrReportRequest(config.paneID, report.state, report.message, state.sessionRef, herdrNextSeq()))
				}
			}
			if reached {
				last := report.state
				state.lastState = &last
				state.lastMessage = report.message
			}
			if stale() {
				return
			}
			select {
			case sig := <-signals:
				if sig.kind == herdrShutdown {
					return
				}
				if stale() {
					if sig.kind == herdrRelease {
						close(sig.done)
					}
					return
				}
				if sig.kind == herdrRelease {
					releaseHerdrPane(&state, config, &fenceHung, sig.done)
					return
				}
				handleHerdrSignal(&state, sig, config)
			default:
			}
		}
	}
}
func releaseHerdrPane(state *herdrReporterState, config HerdrConfig, fenceHung *bool, done chan struct{}) {
	state.released = true
	state.pending = nil
	state.idleDeadline = time.Time{}
	state.retryDeadline = time.Time{}
	target := HerdrSocketTarget(config.socketPath, runtime.GOOS == "windows")
	if !*fenceHung {
		switch paneSocketAcceptable(target) {
		case fenceTimedOut:
			*fenceHung = true
		case fenceAccepted:
			_ = sendHerdrRequest(target, herdrReleaseRequest(config.paneID, herdrNextSeq()))
		}
	}
	close(done)
}
func handleHerdrSignal(s *herdrReporterState, signal herdrSignal, c HerdrConfig) {
	switch signal.kind {
	case herdrSessionStarted:
		s.sessionRef = signal.ref
		s.agentActive = signal.active
		s.retryHoldActive = false
		s.failureBlocked = false
		s.failureMessage = nil
		s.idleDeadline = time.Time{}
		s.retryDeadline = time.Time{}
		publishHerdrForce(s)
	case herdrRunStarted, herdrRetryStarted:
		s.idleDeadline = time.Time{}
		s.retryDeadline = time.Time{}
		s.retryHoldActive = false
		s.failureBlocked = false
		s.failureMessage = nil
		s.agentActive = true
		publishHerdr(s)
	case herdrRunEnded:
		if !s.agentActive {
			return
		}
		s.agentActive = false
		if signal.errorMessage != nil {
			s.idleDeadline = time.Time{}
			s.retryHoldActive = true
			s.failureBlocked = false
			s.failureMessage = signal.errorMessage
			publishHerdr(s)
			s.retryDeadline = time.Now().Add(c.retryGrace)
			return
		}
		s.retryDeadline = time.Time{}
		if signal.moreQueued {
			s.retryHoldActive = false
			s.failureBlocked = false
			s.failureMessage = nil
			if s.idleDeadline.IsZero() {
				s.idleDeadline = time.Now().Add(c.idleDebounce)
			}
			return
		}
		s.idleDeadline = time.Time{}
		s.retryHoldActive = false
		s.failureBlocked = false
		s.failureMessage = nil
		publishHerdr(s)
	}
}
func desiredHerdrState(s *herdrReporterState) (herdrPaneState, *string) {
	if s.failureBlocked {
		message := s.failureMessage
		if message == nil {
			fallback := "provider error"
			message = &fallback
		}
		return herdrBlocked, message
	}
	if s.agentActive || s.retryHoldActive {
		return herdrWorking, nil
	}
	return herdrIdle, nil
}
func publishHerdr(s *herdrReporterState) {
	next, message := desiredHerdrState(s)
	if s.lastState != nil && next == *s.lastState && equalStringPtr(message, s.lastMessage) {
		return
	}
	queueHerdrState(s, next, message)
}
func publishHerdrForce(s *herdrReporterState) {
	next, message := desiredHerdrState(s)
	queueHerdrState(s, next, message)
}
func queueHerdrState(s *herdrReporterState, next herdrPaneState, message *string) {
	s.pending = &herdrPendingReport{state: next, message: message}
}
func equalStringPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
func herdrReportRequest(pane string, state herdrPaneState, message *string, ref HerdrSessionRef, seq uint64) map[string]any {
	params := map[string]any{"pane_id": pane, "source": herdrSource, "agent": herdrAgent, "state": string(state), "seq": seq}
	if message != nil {
		params["message"] = *message
	}
	var target *string
	if ref.Path != nil {
		params["agent_session_path"] = *ref.Path
		target = ref.Path
	} else if ref.ID != nil {
		params["agent_session_id"] = *ref.ID
		target = ref.ID
	}
	if argv := ValidHerdrResumeArgv(target); argv != nil {
		params["resume_argv"] = argv
	}
	return map[string]any{"id": fmt.Sprintf("%s:%d:%s", herdrSource, time.Now().UnixMilli(), herdrRandomSuffix()), "method": "pane.report_agent", "params": params}
}
func herdrReleaseRequest(pane string, seq uint64) map[string]any {
	return map[string]any{"id": fmt.Sprintf("%s:release:%d:%s", herdrSource, time.Now().UnixMilli(), herdrRandomSuffix()), "method": "pane.release_agent", "params": map[string]any{"pane_id": pane, "source": herdrSource, "agent": herdrAgent, "seq": seq}}
}
func herdrRandomSuffix() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return fmt.Sprintf("%x", b)
	}
	return strconv.FormatInt(time.Now().UnixNano(), 36)
}
func ValidHerdrResumeArgv(target *string) []string {
	if target == nil {
		return nil
	}
	value := strings.TrimSpace(*target)
	if value == "" || strings.ContainsRune(value, '\'') {
		return nil
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return nil
		}
	}
	argv := []string{"beehive", "--resume", value}
	total := len(argv)
	for _, part := range argv {
		total += len(part)
	}
	if len(argv) > 64 || total > 8192 {
		return nil
	}
	return argv
}
func HerdrErrorHoldMessage(messages []map[string]any) *string {
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m["role"] != "assistant" {
			continue
		}
		if m["stopReason"] != "error" {
			return nil
		}
		if text, ok := m["errorMessage"].(string); ok && text != "" {
			return &text
		}
		fallback := "provider error"
		return &fallback
	}
	return nil
}

type herdrFenceVerdict uint8

const (
	fenceRejected herdrFenceVerdict = iota
	fenceAccepted
	fenceTimedOut
)

var herdrRefusalLogged atomic.Bool
var herdrUIDOnce sync.Once
var herdrUID uint64
var herdrUIDOK bool

func ownUID() (uint64, bool) {
	herdrUIDOnce.Do(func() {
		f, err := os.CreateTemp("", "pa-herdr-uid-probe-")
		if err != nil {
			return
		}
		defer os.Remove(f.Name())
		info, e := f.Stat()
		_ = f.Close()
		if e != nil {
			return
		}
		herdrUID, herdrUIDOK = uidFromInfo(info)
	})
	return herdrUID, herdrUIDOK
}
func uidFromInfo(info os.FileInfo) (uint64, bool) {
	v := reflect.ValueOf(info.Sys())
	if !v.IsValid() {
		return 0, false
	}
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if !v.IsValid() || v.Kind() != reflect.Struct {
		return 0, false
	}
	field := v.FieldByName("Uid")
	if !field.IsValid() {
		return 0, false
	}
	switch field.Kind() {
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return field.Uint(), true
	}
	return 0, false
}
func paneSocketOwnable(info os.FileInfo, uid uint64) bool {
	if info.Mode()&os.ModeSocket == 0 {
		return false
	}
	owner, ok := uidFromInfo(info)
	return ok && owner == uid
}
func paneSocketAcceptable(target string) herdrFenceVerdict {
	// Windows named pipes use their connect-time ACL model; filesystem
	// ownership fencing applies only to Unix-domain sockets.
	if runtime.GOOS == "windows" {
		return fenceAccepted
	}
	result := make(chan bool, 1)
	go func() {
		info, err := os.Lstat(target)
		if err != nil {
			result <- false
			return
		}
		uid, ok := ownUID()
		result <- ok && paneSocketOwnable(info, uid)
	}()
	select {
	case allowed := <-result:
		if allowed {
			return fenceAccepted
		}
		if herdrRefusalLogged.CompareAndSwap(false, true) {
			fmt.Fprintf(os.Stderr, "herdr: pane socket target %s failed ownership fence; session stays unreported\n", target)
		}
		return fenceRejected
	case <-time.After(herdrSendTimeout):
		return fenceTimedOut
	}
}
func sendHerdrRequest(target string, request map[string]any) bool {
	ctx, cancel := context.WithTimeout(context.Background(), herdrSendTimeout)
	defer cancel()
	conn, err := types.ConnectTransport(ctx, target)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(herdrSendTimeout))
	line, err := json.Marshal(request)
	if err != nil {
		return false
	}
	line = append(line, '\n')
	if _, err = conn.Write(line); err != nil {
		return false
	}
	if unix, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = unix.CloseWrite()
	}
	var response [1]byte
	_, _ = conn.Read(response[:])
	return true
}
