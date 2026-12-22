package web

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// transcribe turns a recording into text with the operator's own <agent dir>/transcribe
// executable, which takes the audio file and prints what was said. GET reports whether it exists.
func (s *appState) transcribe(w http.ResponseWriter, r *http.Request) {
	script := filepath.Join(s.options.AgentDir, "transcribe")
	if r.Method == http.MethodGet {
		info, err := os.Stat(script)
		writeJSON(w, map[string]bool{"available": err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0})
		return
	}
	audio, err := os.CreateTemp("", "beehive-voice-*")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer os.Remove(audio.Name())
	_, err = io.Copy(audio, http.MaxBytesReader(w, r.Body, 25<<20))
	if closeErr := audio.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		http.Error(w, "Could not read the recording: "+err.Error(), http.StatusBadRequest)
		return
	}
	var failure bytes.Buffer
	command := exec.CommandContext(r.Context(), script, audio.Name())
	command.Stderr = &failure
	text, err := command.Output()
	if err != nil {
		lines := strings.Split(strings.TrimSpace(failure.String()), "\n")
		http.Error(w, "Transcription failed: "+err.Error()+" "+lines[len(lines)-1], http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"text": strings.TrimSpace(string(text))})
}
