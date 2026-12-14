package cli

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/csmoke66/beehive/internal/core"
)

const DefaultMaxBytes = 4500000

// MaxAttachmentBytes bounds one PDF or audio attachment.
const MaxAttachmentBytes = 32 << 20

// ImageContent is a prompt attachment; Type is empty for images, otherwise "audio" or "file".
type ImageContent struct {
	Type     string `json:"type,omitempty"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
	Name     string `json:"name,omitempty"`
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

// sniffAttachment recognizes the non-image formats sent as attachments instead of inlined text.
func sniffAttachment(b []byte) (kind, mime string) {
	switch {
	case bytes.HasPrefix(b, []byte("%PDF-")):
		return "file", "application/pdf"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE":
		return "audio", "audio/wav"
	case bytes.HasPrefix(b, []byte("ID3")), len(b) >= 2 && b[0] == 0xff && b[1]&0xe0 == 0xe0 && b[1]&0x06 != 0:
		return "audio", "audio/mpeg"
	}
	return "", ""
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
			p.Images = append(p.Images, ImageContent{Data: imageData, MimeType: mime})
			p.Text += fmt.Sprintf("<file name=\"%s\"></file>\n", path)
		} else if kind, mime := sniffAttachment(b); kind != "" {
			if len(b) > MaxAttachmentBytes {
				p.Text += fmt.Sprintf("<file name=\"%s\">[Attachment omitted: larger than %d MB.]</file>\n", path, MaxAttachmentBytes>>20)
				continue
			}
			attachment := ImageContent{Type: kind, Data: base64.StdEncoding.EncodeToString(b), MimeType: mime}
			if kind == "file" {
				attachment.Name = filepath.Base(path)
			}
			p.Images = append(p.Images, attachment)
			p.Text += fmt.Sprintf("<file name=\"%s\"></file>\n", path)
		} else {
			p.Text += fmt.Sprintf("<file name=\"%s\">\n%s\n</file>\n", path, rustLossyUTF8(b))
		}
	}
	return p, nil
}
