package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/daemon"
	"github.com/csmoke66/beehive/internal/telemetry"
	"golang.org/x/term"
)

// MainWithRuntime is the injectable CLI entry point used by runtime integrations and tests.
func MainWithRuntime(args []string, runtime Runtime) int {
	code, err := mainImplWithRuntime(args, runtime)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %s\n", err)
		return 1
	}
	return code
}
func mainImplWithRuntime(args []string, runtime Runtime) (int, error) {
	if runtime == nil {
		runtime = UnavailableRuntime{}
	}
	version := PackagedVersion()
	telemetry.SetVersion(version)
	if err := daemon.ConfigureAppVersion(version); err != nil {
		return 0, err
	}
	offline := false
	for _, arg := range args {
		if arg == "--offline" {
			offline = true
			break
		}
	}
	if !offline {
		offline = IsTruthyEnvFlag(os.Getenv(EnvOffline))
	}
	if offline {
		_ = os.Setenv(EnvOffline, "1")
	}
	if len(args) == 1 && args[0] == "--beehive-bootstrap" {
		if err := RequireAgentDir(); err != nil {
			return 0, err
		}
		python, err := core.EnsureKernelPython(core.EnsureKernelPythonOptions{})
		if err != nil {
			return 0, err
		}
		fmt.Printf("kernel python: %s\n", python)
		return 0, nil
	}
	if len(args) > 0 && args[0] == "version" {
		fmt.Println(version)
		return 0, nil
	}
	if len(args) > 0 && args[0] == "models" {
		search := ""
		if len(args) > 1 {
			search = args[len(args)-1]
		}
		return RunListModels(search), nil
	}
	publicCommand := handlePublicCommand(args)
	if publicCommand.Handled {
		if publicCommand.ExitCode != nil {
			return *publicCommand.ExitCode, nil
		}
		return 0, nil
	}
	args = publicCommand.Args
	if len(args) > 0 && args[0] == "config" {
		return RunConfig(), nil
	}
	parsed := ParseArgs(args)
	for _, d := range parsed.Diagnostics {
		label := "Warning"
		if d.IsError {
			label = "Error"
		}
		fmt.Fprintf(os.Stderr, "%s: %s\n", label, d.Message)
	}
	for _, d := range parsed.Diagnostics {
		if d.IsError {
			return 1, nil
		}
	}
	appMode := ResolveAppMode(parsed, isTerminal(os.Stdin))
	if publicCommand.AttachAgent != nil && appMode != AppModeInteractive {
		return 0, fmt.Errorf("attach requires an interactive terminal")
	}
	if parsed.ResumeBare && appMode != AppModeInteractive {
		return 0, fmt.Errorf("--resume without a session selector requires an interactive terminal")
	}
	if parsed.Version {
		fmt.Println(version)
		return 0, nil
	}
	if parsed.Help {
		fmt.Println(FormatTopLevelHelp())
		return 0, nil
	}
	if err := RequireAgentDir(); err != nil {
		return 0, err
	}
	if parsed.Export != nil {
		var output *string
		if len(parsed.Messages) > 0 {
			output = &parsed.Messages[0]
		}
		out, err := ExportSession(*parsed.Export, output)
		if err != nil {
			return 1, err
		}
		fmt.Println("Exported to:", out)
		return 0, nil
	}
	if parsed.Mode != nil && (*parsed.Mode == ModeRpc || *parsed.Mode == ModeDaemon || *parsed.Mode == ModeAcp) && len(parsed.FileArgs) > 0 {
		return 0, fmt.Errorf("@file arguments are not supported in RPC, daemon, or ACP mode")
	}
	if os.Getenv(daemon.WorkerRoleEnv) == "1" && len(args) > 0 && args[0] == "worker" {
		return 0, daemon.RunWorker(context.Background())
	}
	if parsed.Fork != nil {
		var conflicts []string
		if parsed.Continue {
			conflicts = append(conflicts, "--continue")
		}
		if parsed.HasResume() {
			conflicts = append(conflicts, "--resume")
		}
		if parsed.NoSession {
			conflicts = append(conflicts, "--no-session")
		}
		if len(conflicts) > 0 {
			return 0, fmt.Errorf("--fork cannot be combined with %s", strings.Join(conflicts, ", "))
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return 0, err
	}
	if parsed.Cwd != nil {
		requested := ExpandTildePath(*parsed.Cwd)
		if err = os.Chdir(requested); err != nil {
			return 0, fmt.Errorf("Cannot use cwd %s: %s", requested, nodeStyleError(err, "chdir", cwd, requested))
		}
		cwd, err = os.Getwd()
		if err != nil {
			return 0, err
		}
	}
	if IsTruthyEnvFlag(os.Getenv(EnvStartupBenchmark)) && appMode != AppModeInteractive {
		return 0, fmt.Errorf("BEEHIVE_STARTUP_BENCHMARK only supports interactive mode")
	}
	agentDir := GetAgentDir()
	if agentDir == "" {
		return 0, fmt.Errorf("cannot resolve agent directory")
	}
	telemetryDisabled := !StartupTelemetryEnabled(agentDir)
	settings := core.NewSettingsManager(core.NewFileSettingsStorage(cwd, agentDir))
	sessionDir := parsed.SessionDir
	if sessionDir != nil {
		v := ExpandTildePath(*sessionDir)
		sessionDir = &v
	} else if v := GetSessionDirEnvOverride(); v != "" {
		sessionDir = &v
	} else {
		sessionDir = settings.GetSessionDir()
	}
	messages := append([]string(nil), parsed.Messages...)
	var stdin *string
	if appMode != AppModeRpc && appMode != AppModeAcp && appMode != AppModeDaemon {
		raw, present := os.LookupEnv(StdinIdleTimeoutMsEnv)
		stdin = ReadPipedStdin(ResolveStdinIdleTimeoutMs(raw, present))
	}
	var fileText *string
	var images []ImageContent
	if len(parsed.FileArgs) > 0 {
		processed, err := ProcessFileArguments(parsed.FileArgs, cwd, settings.GetImageAutoResize())
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1, nil
		}
		if processed.Text != "" {
			fileText = &processed.Text
		}
		images = processed.Images
	}
	initial := BuildInitialMessage(&messages, fileText, stdin).InitialMessage
	imageValues := make([]any, len(images))
	for i := range images {
		imageValues[i] = images[i]
	}
	options := RunOptions{AppMode: appMode, Config: RuntimeConfigFromArgs(parsed, cwd, agentDir, sessionDir, appMode, telemetryDisabled), Session: SessionOptions{ContinueRecent: parsed.Continue, ResumeBare: parsed.ResumeBare, Resume: parsed.Resume, Fork: parsed.Fork, NoSession: parsed.NoSession, SessionDir: sessionDir, CwdFromFlag: parsed.Cwd != nil}, Messages: messages, InitialMessage: initial, InitialImages: imageValues, FileArgs: append([]string(nil), parsed.FileArgs...), DaemonSocket: parsed.DaemonSocket, ListModels: parsed.ListModels, Verbose: parsed.Verbose, Offline: parsed.Offline, AgentsViewRequested: publicCommand.ExplicitAgentsView, AttachAgent: publicCommand.AttachAgent}
	return runtime.Run(options)
}
func nodeStyleError(err error, operation, from, to string) string {
	if os.IsNotExist(err) {
		return fmt.Sprintf("ENOENT: no such file or directory, %s '%s' -> '%s'", operation, from, to)
	}
	if errors.Is(err, syscall.ENOTDIR) {
		return fmt.Sprintf("ENOTDIR: not a directory, %s '%s' -> '%s'", operation, from, to)
	}
	if os.IsPermission(err) {
		return fmt.Sprintf("EACCES: permission denied, %s '%s' -> '%s'", operation, from, to)
	}
	return err.Error()
}

func isTerminal(f *os.File) bool {
	return term.IsTerminal(int(f.Fd()))
}
func resolveCLIResourcePaths(paths []string, cwd string) []string {
	out := make([]string, len(paths))
	for i, v := range paths {
		if filepath.IsAbs(v) {
			out[i] = v
		} else {
			out[i] = filepath.Join(cwd, v)
		}
	}
	return out
}
