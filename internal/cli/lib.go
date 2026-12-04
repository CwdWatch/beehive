package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	mode := ResolveAppMode(parsed, isTerminal(os.Stdin))
	if parsed.Version {
		fmt.Println(PackagedVersion())
		return 0, nil
	}
	if parsed.Help {
		usage()
		return 0, nil
	}
	if parsed.ResumeBare && mode != AppModeInteractive {
		return 0, fmt.Errorf("--resume without a session selector requires an interactive terminal")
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
	cwd, e := os.Getwd()
	if e != nil {
		return 0, e
	}
	if parsed.Cwd != nil {
		requested := ExpandTildePath(*parsed.Cwd)
		if e = os.Chdir(requested); e != nil {
			return 0, fmt.Errorf("Cannot use cwd %s: %w", requested, e)
		}
		cwd, e = os.Getwd()
		if e != nil {
			return 0, e
		}
	}
	if IsTruthyEnvFlag(os.Getenv(EnvStartupBenchmark)) && mode != AppModeInteractive {
		return 0, fmt.Errorf("BEEHIVE_STARTUP_BENCHMARK only supports interactive mode")
	}
	agentDir := GetAgentDir()
	if agentDir == "" {
		return 0, fmt.Errorf("cannot resolve agent directory")
	}
	if parsed.Offline || IsTruthyEnvFlag(os.Getenv(EnvOffline)) {
		_ = os.Setenv(EnvOffline, "1")
	}
	if len(parsed.FileArgs) > 0 && (mode == AppModeRpc || mode == AppModeDaemon || mode == AppModeAcp) {
		return 0, fmt.Errorf("@file arguments are not supported in RPC, daemon, or ACP mode")
	}
	var stdin *string
	if mode != AppModeRpc && mode != AppModeAcp && mode != AppModeDaemon {
		v := ReadPipedStdin(ResolveStdinIdleTimeoutMs(os.Getenv(StdinIdleTimeoutMsEnv), os.Getenv(StdinIdleTimeoutMsEnv) != ""))
		stdin = v
	}
	messages := append([]string(nil), parsed.Messages...)
	var fileText *string
	var images []ImageContent
	if len(parsed.FileArgs) > 0 {
		processed, err := ProcessFileArguments(parsed.FileArgs, cwd, true)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1, nil
		}
		if processed.Text != "" {
			fileText = &processed.Text
		}
		images = processed.Images
	}
	first := BuildInitialMessage(&messages, fileText, stdin).InitialMessage
	sessionDir := parsed.SessionDir
	if sessionDir != nil {
		v := ExpandTildePath(*sessionDir)
		sessionDir = &v
	} else if v := GetSessionDirEnvOverride(); v != "" {
		sessionDir = &v
	}
	cfg := RuntimeConfigFromArgs(parsed, cwd, agentDir, sessionDir, mode, !StartupTelemetryEnabled(agentDir))
	opts := RunOptions{AppMode: mode, Config: cfg, Session: SessionOptions{ContinueRecent: parsed.Continue, ResumeBare: parsed.ResumeBare, Resume: parsed.Resume, Fork: parsed.Fork, NoSession: parsed.NoSession, SessionDir: sessionDir, CwdFromFlag: parsed.Cwd != nil}, Messages: messages, FileArgs: append([]string(nil), parsed.FileArgs...), DaemonSocket: parsed.DaemonSocket, ListModels: parsed.ListModels, InitialMessage: first, Verbose: parsed.Verbose, Offline: parsed.Offline, InitialImages: func() []any {
		v := make([]any, len(images))
		for i := range images {
			v[i] = images[i]
		}
		return v
	}()}
	if result, err := runtime.Run(opts); err != nil {
		return 0, err
	} else {
		return result, nil
	}
}
func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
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
