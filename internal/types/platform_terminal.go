package types

type TtyCooked string

const (
	TtyCookedAlreadyCooked TtyCooked = "already_cooked"
	TtyCookedRepaired      TtyCooked = "repaired"
	TtyCookedUnavailable   TtyCooked = "unavailable"
)

func RestartOutput()             {}
func EnsureCookedTty() TtyCooked { return TtyCookedUnavailable }
