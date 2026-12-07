package cli

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"

	"github.com/csmoke66/beehive/internal/core"
)

const DefaultMaxBytes = 4500000

type ImageContent struct {
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}
type ProcessedFiles struct {
	Text   string
	Images []ImageContent
}
type FileProcessingError struct{ Message string }

func (e FileProcessingError) Error() string { return e.Message }
func sniffImage(b []byte) string {
	if len(b) >= 8 && string(b[:8]) == "\x89PNG\r\n\x1a\n" {
		return "image/png"
	}
	if len(b) >= 3 && b[0] == 255 && b[1] == 216 && b[2] == 255 {
		return "image/jpeg"
	}
	if len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a") {
		return "image/gif"
	}
	if len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
		return "image/webp"
	}
	return ""
}
func ProcessFileArguments(args []string, cwd string, autoResize bool) (ProcessedFiles, error) {
	var p ProcessedFiles
	for _, arg := range args {
		path := core.ResolveReadPath(arg, cwd)
		info, e := os.Stat(path)
		if e != nil {
			return p, FileProcessingError{"Error: File not found: " + path}
		}
		if info.Size() == 0 {
			continue
		}
		b, e := os.ReadFile(path)
		if e != nil {
			message := e.Error()
			var errno syscall.Errno
			if errors.As(e, &errno) {
				message = errno.Error()
				message = strings.ToUpper(message[:1]) + message[1:]
				message = fmt.Sprintf("%s (os error %d)", message, errno)
			}
			return p, FileProcessingError{fmt.Sprintf("Error: Could not read file %s: %s", path, message)}
		}
		if mime := sniffImage(b); mime != "" {
			imageData := base64.StdEncoding.EncodeToString(b)
			if autoResize && len(imageData) > DefaultMaxBytes {
				p.Text += fmt.Sprintf("<file name=\"%s\">[Image omitted: could not be resized below the inline image size limit.]</file>\n", path)
				continue
			}
			p.Images = append(p.Images, ImageContent{imageData, mime})
			p.Text += fmt.Sprintf("<file name=\"%s\"></file>\n", path)
		} else {
			p.Text += fmt.Sprintf("<file name=\"%s\">\n%s\n</file>\n", path, strings.ToValidUTF8(string(b), "�"))
		}
	}
	return p, nil
}
