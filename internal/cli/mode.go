package cli

// AppMode is a selected headless or interactive execution mode.
type AppMode string

const (
	AppModeInteractive AppMode = "interactive"
	AppModePrint       AppMode = "print"
	AppModeJson        AppMode = "json"
	AppModeRpc         AppMode = "rpc"
	AppModeAcp         AppMode = "acp"
	AppModeDaemon      AppMode = "daemon"
)

func ResolveAppMode(parsed Args, stdinIsTTY bool) AppMode {
	if parsed.Mode != nil {
		switch *parsed.Mode {
		case ModeDaemon:
			return AppModeDaemon
		case ModeRpc:
			return AppModeRpc
		case ModeAcp:
			return AppModeAcp
		case ModeJson:
			return AppModeJson
		}
	}
	if parsed.Print || !stdinIsTTY {
		return AppModePrint
	}
	return AppModeInteractive
}
func (m AppMode) String() string { return string(m) }
