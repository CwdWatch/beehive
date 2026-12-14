// Command attachment-smoke sends one tiny image, PDF and WAV to a provider model
// and reports whether the model saw each one. It uses real credentials from the
// agent directory, so run it by hand:
//
//	go run ./scripts/attachment-smoke -agent-dir ~/.beehive/agent -model openai/gpt-6.3-astra
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

type probe struct {
	kind, prompt string
	block        types.UserContentBlock
	seen         func(reply string) bool
}

func redPNG() string {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for x := 0; x < 16; x++ {
		for y := 0; y < 16; y++ {
			img.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func secretPDF() string {
	stream := "BT /F1 18 Tf 20 100 Td (The secret word is PINEAPPLE42) Tj ET"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 150] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, body := range objects {
		offsets[i] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// toneWAV is one second of a 440 Hz sine tone (8 kHz, 16-bit mono).
func toneWAV() string {
	const rate = 8000
	samples := make([]byte, rate*2)
	for i := 0; i < rate; i++ {
		binary.LittleEndian.PutUint16(samples[i*2:], uint16(int16(12000*math.Sin(2*math.Pi*440*float64(i)/rate))))
	}
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+len(samples)))
	buf.WriteString("WAVEfmt ")
	for _, field := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16)} {
		_ = binary.Write(&buf, binary.LittleEndian, field)
	}
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(samples)))
	buf.Write(samples)
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func main() {
	agentDir := flag.String("agent-dir", "", "agent directory holding auth.json and models.json")
	selector := flag.String("model", "", "provider/model-id, for example anthropic/claude-fable-5")
	only := flag.String("only", "", "run one probe: image, file or audio (default all)")
	flag.Parse()
	provider, id, ok := strings.Cut(*selector, "/")
	if *agentDir == "" || !ok {
		fmt.Fprintln(os.Stderr, "usage: attachment-smoke -agent-dir DIR -model provider/model-id [-only image|file|audio]")
		os.Exit(2)
	}
	registry, err := core.NewModelRegistryFromAgentDir(*agentDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "load agent dir:", err)
		os.Exit(1)
	}
	var model *types.Model
	for _, candidate := range registry.GetAll() {
		if candidate.Provider == provider && candidate.ID == id {
			c := candidate
			model = &c
		}
	}
	if model == nil {
		fmt.Fprintf(os.Stderr, "model %s not in the catalog\n", *selector)
		os.Exit(1)
	}
	auth := registry.GetAPIKeyAndHeaders(model, nil)
	if auth.Error != nil || auth.APIKey == nil {
		fmt.Fprintln(os.Stderr, "no credential for provider", provider)
		os.Exit(1)
	}
	fmt.Printf("model %s api=%s input=%v\n", *selector, model.Api, model.Input)

	probes := []probe{
		{"image", "What color is this image? Answer with one word.", types.UserContentBlock{Type: "image", Data: redPNG(), MimeType: "image/png"},
			func(r string) bool { return strings.Contains(strings.ToLower(r), "red") }},
		{"file", "What is the secret word in the attached PDF? Answer with the word only.", types.UserContentBlock{Type: "file", Data: secretPDF(), MimeType: "application/pdf", Name: "secret.pdf"},
			func(r string) bool { return strings.Contains(strings.ToUpper(r), "PINEAPPLE42") }},
		{"audio", "Describe the attached audio clip in one sentence (is it speech, music or a tone, and roughly what pitch?).", types.UserContentBlock{Type: "audio", Data: toneWAV(), MimeType: "audio/wav"},
			func(r string) bool {
				l := strings.ToLower(r)
				if strings.Contains(l, "can't") || strings.Contains(l, "can’t") || strings.Contains(l, "cannot") || strings.Contains(l, "no audio") {
					return false
				}
				return strings.Contains(l, "tone") || strings.Contains(l, "beep") || strings.Contains(l, "sine") || strings.Contains(l, "440")
			}},
	}
	failed := false
	for _, p := range probes {
		if *only != "" && *only != p.kind {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		msg := types.Message{Role: "user", User: &types.UserMessage{Content: types.UserContent{Blocks: []types.UserContentBlock{{Type: "text", Text: p.prompt}, p.block}}, Timestamp: uint64(time.Now().UnixMilli())}}
		reply, err := ai.CompleteSimple(model, &ai.Context{Messages: []types.Message{msg}}, &ai.SimpleStreamOptions{Base: ai.StreamOptions{Signal: ctx, APIKey: auth.APIKey, Headers: auth.Headers}})
		cancel()
		switch {
		case err != nil:
			fmt.Printf("%-5s ERROR %v\n", p.kind, err)
			failed = true
		case reply.StopReason == types.StopReasonError:
			detail := ""
			if reply.ErrorMessage != nil {
				detail = *reply.ErrorMessage
			}
			fmt.Printf("%-5s ERROR %s\n", p.kind, detail)
			failed = true
		default:
			text := replyText(reply)
			verdict := "SAW IT"
			if !p.seen(text) {
				verdict = "NOT SEEN (or unexpected answer)"
				failed = true
			}
			fmt.Printf("%-5s %s: %q\n", p.kind, verdict, text)
		}
	}
	if failed {
		os.Exit(1)
	}
}

func replyText(m *types.AssistantMessage) string {
	var parts []string
	for _, b := range m.Content {
		if b.Type == "text" && b.Text != nil {
			parts = append(parts, b.Text.Text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}
