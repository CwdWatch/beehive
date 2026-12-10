package cli

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestWebPortAcceptsLeadingPlus(t *testing.T) {
	parsed, err := parseWebCommandArgs([]string{"--port", "+7878"})
	if err != nil || parsed.port == nil || *parsed.port != 7878 {
		t.Fatalf("parseWebCommandArgs = %+v, %v; want port 7878", parsed, err)
	}
}

func TestInteractiveLaunchSendsSessionPathOutsideConfig(t *testing.T) {
	for _, name := range []string{"resume", "fork"} {
		t.Run(name, func(t *testing.T) {
			fork := name == "fork"
			dir := t.TempDir()
			launchCWD := dir
			if fork {
				launchCWD = t.TempDir()
			}
			t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
			path := "saved"
			source := fmt.Sprintf(`{"type":"session","version":3,"id":"saved","cwd":%q,"timestamp":"t"}`, dir)
			store, err := core.TranscriptsForHome(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Create(context.Background(), path, source); err != nil {
				t.Fatal(err)
			}
			socket := filepath.Join(dir, "resume.sock")
			listener, err := types.BindTransport(socket)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			server := make(chan error, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					server <- err
					return
				}
				defer conn.Close()
				if _, err = fmt.Fprintln(conn, `{"type":"daemon_hello","protocol":{"name":"beehive.daemon","version":7}}`); err != nil {
					server <- err
					return
				}
				var request struct {
					ID      string
					Command struct {
						Type, SessionPath string
						Config            struct {
							Cwd, SessionPath, Provider, Model, Thinking string
							Models                                      json.RawMessage
						}
						ActiveSessionID, Message string
						Images                   []map[string]string
					}
				}
				decoder := json.NewDecoder(conn)
				if err = decoder.Decode(&request); err != nil {
					server <- err
					return
				}
				cmd := request.Command
				if cmd.Type != "create" || cmd.Config.Cwd != launchCWD || cmd.Config.SessionPath != "" || (!fork && cmd.SessionPath != path) {
					server <- fmt.Errorf("create request = %+v", request)
					return
				}
				if cmd.Config.Provider != "faux" || cmd.Config.Model != "example" || cmd.Config.Thinking != "off" {
					server <- fmt.Errorf("missing session model overrides: %+v", cmd.Config)
					return
				}
				wantModels := `["example*:low","fallback"]`
				if fork {
					wantModels = `[]`
				}
				if string(cmd.Config.Models) != wantModels {
					server <- fmt.Errorf("models = %s, want %s", cmd.Config.Models, wantModels)
					return
				}
				if fork {
					header, ok := core.ReadSessionHeader(cmd.SessionPath)
					if !ok || cmd.SessionPath == path || header.ID == "saved" || header.CWD != launchCWD || header.ParentSession == nil || *header.ParentSession != path {
						server <- fmt.Errorf("invalid fork at %q: %+v", cmd.SessionPath, header)
						return
					}
				}
				_, err = fmt.Fprintf(conn, `{"type":"response","id":%q,"command":"create","success":true,"data":{"activeSessionId":"resumed"}}`+"\n", request.ID)
				if err != nil {
					server <- err
					return
				}
				if err = decoder.Decode(&request); err != nil {
					server <- err
					return
				}
				cmd = request.Command
				if cmd.Type != "prompt" || cmd.ActiveSessionID != "resumed" || cmd.Message != "hello" || len(cmd.Images) != 1 || cmd.Images[0]["type"] != "image" || cmd.Images[0]["data"] != "fixture" || cmd.Images[0]["mimeType"] != "image/png" {
					server <- fmt.Errorf("initial prompt request = %+v", request)
					return
				}
				_, err = fmt.Fprintf(conn, `{"type":"response","id":%q,"command":"prompt","success":true}`+"\n", request.ID)
				server <- err
			}()
			selector, message := "saved", "hello"
			session := SessionOptions{Resume: &selector}
			if fork {
				selector = path
				session = SessionOptions{Fork: &selector, SessionDir: &dir}
			}
			options := RunOptions{Config: RuntimeConfig{Cwd: launchCWD, AgentDir: dir}, Session: session}
			if fork && interactiveWebOptions(options).startup == nil {
				t.Fatal("interactive launch dropped --fork without an initial message")
			}
			provider, model, thinking := "faux", "example", "off"
			options.Config.Provider, options.Config.Model, options.Config.Thinking = &provider, &model, &thinking
			patterns := []string{"example*:low", "fallback"}
			if fork {
				patterns = nil // A non-nil option with no entries clears the scope.
			}
			options.Config.Models = &patterns
			options.InitialMessage = &message
			options.InitialImages = []any{ImageContent{Data: "fixture", MimeType: "image/png"}}
			active, err := startInteractiveSession(socket, &options)
			_ = listener.Close() // Unblock Accept if startup failed before dialing.
			if serverErr := <-server; serverErr != nil {
				t.Fatal(serverErr)
			}
			if err != nil || active != "resumed" {
				t.Fatalf("opened session = %q (%v)", active, err)
			}
			if after, err := store.Header(context.Background(), path); err != nil || after != source {
				t.Fatalf("source transcript changed: %q (%v)", after, err)
			}
		})
	}
}

func TestInteractiveContinueOffersCandidateWithoutResuming(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"onboardingCompleted":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Create(context.Background(), "candidate", fmt.Sprintf(`{"type":"session","version":3,"id":"candidate","cwd":%q,"timestamp":"t"}`, dir)); err != nil {
		t.Fatal(err)
	}
	options := RunOptions{Config: RuntimeConfig{Cwd: dir, AgentDir: dir}, Session: SessionOptions{ContinueRecent: true, SessionDir: &dir}}
	args := interactiveWebOptions(options)
	if args.startup != nil || args.port == nil || *args.port != 0 || !strings.Contains(args.continueSession, "continue=candidate") {
		t.Fatalf("expected a confirmation on a dedicated listener: %+v", args)
	}
	prompt := "private continuation prompt"
	options.InitialMessage = &prompt
	withPrompt := interactiveWebOptions(options)
	if withPrompt.startup == nil || withPrompt.continueSession != args.continueSession {
		t.Fatalf("prompt changed saved-session selection instead of being staged for confirmation: %+v", withPrompt)
	}
}

func TestInteractiveBareResumeOpensPickerBeforeCreating(t *testing.T) {
	prompt := "fixture"
	args := interactiveWebOptions(RunOptions{Session: SessionOptions{ResumeBare: true}, InitialMessage: &prompt})
	if !args.showSessionPicker || args.startup == nil || args.startup.InitialMessage == nil || *args.startup.InitialMessage != prompt || args.port == nil || *args.port != 0 {
		t.Fatalf("bare resume did not open the picker before creation: %+v", args)
	}
}

func TestInteractivePickerStagesExplicitCWDWithoutOtherOverrides(t *testing.T) {
	cwd := t.TempDir()
	options := RunOptions{Config: RuntimeConfig{Cwd: cwd}, Session: SessionOptions{CwdFromFlag: true}}
	if args := interactiveWebOptions(options); args.startup != nil {
		t.Fatal("plain --cwd should not create a session on launch")
	}
	options.Session.ResumeBare = true
	args := interactiveWebOptions(options)
	if !args.showSessionPicker || args.startup == nil || !args.startup.Session.CwdFromFlag || args.startup.Config.Cwd != cwd {
		t.Fatalf("picker lost explicit cwd: %+v", args)
	}
}

func TestInteractivePickerResolvesSessionDirAgainstLaunchCWD(t *testing.T) {
	cwd, dir, configured := t.TempDir(), "saved & old", "ignored"
	args := interactiveWebOptions(RunOptions{Config: RuntimeConfig{Cwd: cwd, SessionDir: &configured}, Session: SessionOptions{ResumeBare: true, SessionDir: &dir}})
	if !args.showSessionPicker || args.pickerSessionDir == nil || *args.pickerSessionDir != filepath.Join(cwd, dir) {
		t.Fatalf("picker did not use the requested directory: %+v", args)
	}
}

func TestInteractiveNoSessionUsesDedicatedBrowserStartup(t *testing.T) {
	args := interactiveWebOptions(RunOptions{Session: SessionOptions{NoSession: true, ContinueRecent: true}})
	if args.startup == nil || !args.startup.Session.NoSession || args.port == nil || *args.port != 0 || args.continueSession != "" {
		t.Fatalf("in-memory launch did not request dedicated browser startup: %+v", args)
	}
}

func TestInteractiveResourcesOpenFreshSessionWithOverrides(t *testing.T) {
	prompt := ""
	cwd := t.TempDir()
	config := RuntimeConfig{
		Cwd: cwd, SystemPrompt: &prompt, AppendSystemPrompt: []string{"one", "two"},
		Skills: []string{"skill.md"}, PromptTemplates: []string{"template.md"},
	}
	args := interactiveWebOptions(RunOptions{Config: config})
	if args.startup == nil || args.port == nil || *args.port != 0 {
		t.Fatalf("resource flags did not request a dedicated session: %+v", args)
	}
	got := interactiveCreateConfig(args.startup.Config, cwd, "sessions")
	want := map[string]any{
		"cwd": cwd, "sessionDir": "sessions", "executionMode": "interactive",
		"systemPrompt": "", "appendSystemPrompt": []string{"one", "two"},
		"skills": []string{"skill.md"}, "promptTemplates": []string{"template.md"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("create config = %#v, want %#v", got, want)
	}
}

func TestInteractiveModelFlagsOpenFreshSession(t *testing.T) {
	model := "example"
	patterns := []string{"example*"}
	cwd := t.TempDir()
	for _, config := range []RuntimeConfig{{Cwd: cwd, Model: &model}, {Cwd: cwd, Models: &patterns}} {
		args := interactiveWebOptions(RunOptions{Config: config})
		if args.startup == nil || args.port == nil || *args.port != 0 {
			t.Fatalf("model flags did not request a dedicated interactive session: %+v", args)
		}
	}
}

func TestInteractiveWebOptionsKeepExplicitLaunchTarget(t *testing.T) {
	t.Setenv(EnvDaemonSocket, "")
	cwd, socket := t.TempDir(), "isolated.sock"
	args := interactiveWebOptions(RunOptions{Config: RuntimeConfig{Cwd: cwd}, DaemonSocket: &socket})
	if !args.open || !args.host.IsLoopback() || args.daemonSocket == nil || *args.daemonSocket != socket || args.cwd == nil || *args.cwd != cwd || args.port == nil || *args.port != 0 {
		t.Fatalf("interactive explicit launch options: %+v", args)
	}
	args = interactiveWebOptions(RunOptions{Config: RuntimeConfig{Cwd: cwd}})
	if args.port != nil {
		t.Fatal("an implicit launch should keep the configured web port")
	}
}

func TestResolveWebCommandPortUsesConfiguredDaemonPort(t *testing.T) {
	agentDir := t.TempDir()
	settings := filepath.Join(agentDir, "settings.json")
	if err := os.WriteFile(settings, []byte(`{"webServer":{"port":17991}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveWebCommandPort(webCommandArgs{}, t.TempDir(), agentDir); got != 17991 {
		t.Fatalf("configured web port = %d, want 17991", got)
	}
	explicitPort := uint16(19001)
	if got := resolveWebCommandPort(webCommandArgs{port: &explicitPort}, t.TempDir(), agentDir); got != explicitPort {
		t.Fatalf("explicit web port = %d, want %d", got, explicitPort)
	}
}

func TestWebTokenPersistsUUIDv4(t *testing.T) {
	dir := t.TempDir()
	token, err := webToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := hex.DecodeString(token)
	if err != nil || len(decoded) != 16 || decoded[6]>>4 != 4 || decoded[8]>>6 != 2 {
		t.Fatalf("token %q is not a simple UUID v4", token)
	}
	again, err := webToken(dir)
	if err != nil || again != token {
		t.Fatalf("persisted token = %q, %v; want %q", again, err, token)
	}
}

func TestWebCommandMalformedOptions(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--port", "bad"}, "--port expects a number: invalid digit found in string"},
		{[]string{"--port", ""}, "--port expects a number: cannot parse integer from empty string"},
		{[]string{"--port", "65536"}, "--port expects a number: number too large to fit in target type"},
		{[]string{"--host", "bad"}, "--host expects an IP address: invalid IP address syntax"},
	}
	for _, tc := range cases {
		_, err := parseWebCommandArgs(tc.args)
		if err == nil || err.Error() != tc.want {
			t.Errorf("parseWebCommandArgs(%q) = %v, want %q", tc.args, err, tc.want)
		}
	}
}
