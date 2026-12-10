package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"

	"github.com/csmoke66/beehive/internal/core"
)

// ExportSession writes a standalone viewer of a saved session.
func ExportSession(input string, output *string) (string, error) {
	data, err := core.SessionDataFromFile(GetAgentDir(), input)
	if errors.Is(err, core.ErrNoTranscript) {
		return "", fmt.Errorf("File not found: %s", input)
	}
	if err != nil {
		return "", err
	}
	out, err := core.ExportSessionToHTML(data, input, output)
	var pathErr *os.PathError
	var errno syscall.Errno
	if errors.As(err, &pathErr) && errors.As(pathErr.Err, &errno) {
		message := errno.Error()
		return "", fmt.Errorf("%s%s (os error %d)", strings.ToUpper(message[:1]), message[1:], errno)
	}
	return out, err
}

func RunSessionExport(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "--export requires a value")
		return 1
	}
	var output *string
	if len(args) > 1 {
		output = &args[1]
	}
	out, err := ExportSession(args[0], output)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("Exported to:", out)
	return 0
}
