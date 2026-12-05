//go:build !linux

package types

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func openProcessTTY() *os.File {
	f, e := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if e == nil {
		return f
	}
	f, e = os.OpenFile("/dev/fd/0", os.O_RDWR, 0)
	if e == nil {
		return f
	}
	return nil
}
func runTTYCommand(f *os.File, args ...string) (string, error) {
	cmd := exec.Command("stty", args...)
	cmd.Stdin = f
	b, e := cmd.CombinedOutput()
	return string(b), e
}
func RestartOutput() {
	f := openProcessTTY()
	if f == nil {
		return
	}
	defer f.Close()
	state, e := runTTYCommand(f, "-g")
	if e != nil {
		return
	}
	if _, e = runTTYCommand(f, "-ixon"); e == nil {
		_, _ = runTTYCommand(f, strings.TrimSpace(state))
	}
}
func EnsureCookedTty() TtyCooked {
	f := openProcessTTY()
	if f == nil {
		return TtyCookedUnavailable
	}
	defer f.Close()
	state, e := runTTYCommand(f, "-a")
	if e != nil {
		return TtyCookedUnavailable
	}
	tokens := strings.FieldsFunc(state, func(r rune) bool { return r == ' ' || r == '\t' || r == ';' || r == '\n' })
	canonical, echo := false, false
	for _, v := range tokens {
		canonical = canonical || v == "icanon"
		echo = echo || v == "echo"
	}
	if canonical && echo {
		return TtyCookedAlreadyCooked
	}
	if _, e = runTTYCommand(f, "sane"); e != nil {
		_, _ = fmt.Fprint(os.Stderr, "Beehive: a raw terminal could not be repaired.\n")
		return TtyCookedUnavailable
	}
	return TtyCookedRepaired
}
