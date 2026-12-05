package cli

import (
	"fmt"
	"os"

	"github.com/csmoke66/beehive/internal/core"
)

// ExportSession writes a standalone viewer of a saved session.
func ExportSession(input string, output *string) (string, error) {
	data, err := core.SessionDataFromFile(input)
	if os.IsNotExist(err) {
		return "", fmt.Errorf("File not found: %s", input)
	}
	if err != nil {
		return "", err
	}
	return core.ExportSessionToHTML(data, input, output)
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
