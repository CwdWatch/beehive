package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/pprof"
	"syscall"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// RunWorker starts the process-local worker selected by the supervisor environment.
func RunWorker(ctx context.Context) error {
	if os.Getenv(WorkerRoleEnv) != "1" {
		return fmt.Errorf("worker mode requires %s=1", WorkerRoleEnv)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	config, err := WorkerConfigFromEnv()
	if err != nil {
		return err
	}
	registration := StartRegistration(config)
	if registration != nil {
		defer registration.stop()
	}

	var worker *Worker
	queuedSteeringProbe := func() bool { return workerHasQueuedSteering(worker) }
	engine, err := workerEngineFromConfig(config, queuedSteeringProbe)
	if err != nil {
		return fmt.Errorf("start session engine: %w", err)
	}
	worker = NewWorker(config, engine)
	worker.SetRegistration(registration)
	if agentEngine, ok := engine.(*AgentSessionEngine); ok {
		worker.installWorkerEngineWiring(agentEngine)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go dumpGoroutinesOnSignal(runCtx, os.Stderr)
	if registration != nil {
		go func() {
			select {
			case <-registration.Retired():
				slogDaemonError("worker registration refused", fmt.Errorf("the supervisor no longer owns this identity"))
				_ = worker.HandleShutdown(runCtx, json.RawMessage(`{}`))
				if err := worker.CloseListenerThenCleanupSocket(runCtx); err != nil {
					slogDaemonError("close refused worker listener", err)
				}
				cancel()
			case <-runCtx.Done():
			}
		}()
	}
	return worker.serve(runCtx)
}

func workerHasQueuedSteering(worker *Worker) bool {
	return worker != nil && worker.coreSnapshot().SteeringCount != 0
}

// dumpGoroutinesOnSignal writes every goroutine's stack to out on SIGUSR1 without stopping the
// worker, so a hung session can be diagnosed in place (kill -USR1 <worker pid>).
func dumpGoroutinesOnSignal(ctx context.Context, out io.Writer) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGUSR1)
	defer signal.Stop(signals)
	for {
		select {
		case <-ctx.Done():
			return
		case <-signals:
			fmt.Fprintf(out, "beehive: goroutine dump at %s\n", time.Now().UTC().Format(time.RFC3339Nano))
			_ = pprof.Lookup("goroutine").WriteTo(out, 2)
		}
	}
}

// workerEngineFromConfig builds the worker's engine. A configuration error fails the worker; it
// never falls back to a scripted engine, which would answer the user with fake replies.
func workerEngineFromConfig(config WorkerConfig, queuedSteeringProbe func() bool) (SessionEngine, error) {
	var scriptConfig struct {
		Engine string `json:"engine"`
	}
	scriptPresent := len(config.Script) != 0
	if scriptPresent {
		_ = json.Unmarshal(config.Script, &scriptConfig)
	}
	faux := scriptPresent && scriptConfig.Engine == "faux"
	if scriptPresent && !faux {
		engine, err := NewScriptedEngine(config.Script)
		if err != nil {
			return nil, err
		}
		return engine, nil
	}

	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}
	var provider, model *string
	if !scriptPresent {
		if value, ok := os.LookupEnv("BEEHIVE_MODEL_PROVIDER"); ok {
			provider = &value
		}
		if value, ok := os.LookupEnv("BEEHIVE_MODEL"); ok {
			model = &value
		}
	}
	var fauxScript *string
	if faux {
		value := string(config.Script)
		fauxScript = &value
	}
	agentEngine, err := NewAgentSessionEngine(AgentEngineConfig{
		CWD:                 cwd,
		AgentDir:            config.AgentDir,
		Provider:            provider,
		Model:               model,
		FauxScript:          fauxScript,
		SupervisorLink:      &SupervisorLinkConfig{SocketPath: config.SupervisorSocketPath, ActiveSessionID: config.ActiveSessionID, WorkerToken: config.Token},
		CronStore:           &KernelCronWiring{Store: core.NewSessionArtifactCronJobStore()},
		QueuedSteeringProbe: queuedSteeringProbe,
	})
	if err != nil {
		return nil, err
	}
	return agentEngine, nil
}

func (w *Worker) serve(ctx context.Context) error {
	if w == nil {
		return fmt.Errorf("worker is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil
	}
	if err := w.Start(ctx); err != nil {
		return err
	}
	defer w.Stop()
	if ctx.Err() != nil {
		return nil
	}
	return w.ServeConnections(ctx)
}
