package ai

import (
	"context"
	"fmt"
	"html"
	"net"
	"net/http"
	"os"
	"sync"
)

const CallbackHostEnv = "BEEHIVE_OAUTH_CALLBACK_HOST"
const CallbackPort = 53692
const CallbackPath = "/callback"
const AnthropicRedirectURI = "http://localhost:53692/callback"

type CallbackCode struct {
	Code  string
	State string
}
type AnthropicCallbackServer struct {
	listener net.Listener
	server   *http.Server
	mu       sync.Mutex
	value    *CallbackCode
	settled  chan struct{}
	once     sync.Once
	port     uint16
}

func StartAnthropicCallbackServer(state string) (*AnthropicCallbackServer, error) {
	host := os.Getenv(CallbackHostEnv)
	if host == "" {
		host = "127.0.0.1"
	}
	return BindAnthropicCallbackServer(host, CallbackPort, state)
}
func BindAnthropicCallbackServer(host string, port uint16, state string) (*AnthropicCallbackServer, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(port)))
	if err != nil {
		return nil, fmt.Errorf("port %d: %w", port, err)
	}
	s := &AnthropicCallbackServer{listener: ln, settled: make(chan struct{}), port: uint16(ln.Addr().(*net.TCPAddr).Port)}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != CallbackPath {
			writeAnthropicCallbackPage(w, http.StatusNotFound, "Callback route not found.", nil)
			return
		}
		q := r.URL.Query()
		if q.Has("error") {
			d := "Error: " + q.Get("error")
			writeAnthropicCallbackPage(w, http.StatusBadRequest, "Anthropic authentication did not complete.", &d)
			return
		}
		code, stateValue := q.Get("code"), q.Get("state")
		if code == "" || stateValue == "" {
			writeAnthropicCallbackPage(w, http.StatusBadRequest, "Missing code or state parameter.", nil)
			return
		}
		if stateValue != state {
			writeAnthropicCallbackPage(w, http.StatusBadRequest, "State mismatch.", nil)
			return
		}
		s.settle(&CallbackCode{Code: code, State: stateValue})
		writeAnthropicCallbackPage(w, http.StatusOK, "Anthropic authentication completed. You can close this window.", nil)
	})
	s.server = &http.Server{Handler: mux}
	go func() { _ = s.server.Serve(ln) }()
	return s, nil
}
func (s *AnthropicCallbackServer) settle(code *CallbackCode) {
	s.once.Do(func() { s.mu.Lock(); s.value = code; s.mu.Unlock(); close(s.settled) })
}
func (s *AnthropicCallbackServer) Cancel()      { s.settle(nil) }
func (s *AnthropicCallbackServer) Port() uint16 { return s.port }
func (s *AnthropicCallbackServer) WaitForCode(ctx context.Context) (*CallbackCode, error) {
	select {
	case <-s.settled:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.value, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (s *AnthropicCallbackServer) Close() error {
	if s == nil || s.server == nil {
		return nil
	}
	return s.server.Close()
}
func writeAnthropicCallbackPage(w http.ResponseWriter, status int, message string, details *string) {
	d := ""
	if details != nil {
		d = `<div class="details">` + html.EscapeString(*details) + `</div>`
	}
	body := `<!doctype html><html lang="en"><head><meta charset="utf-8"/><meta name="viewport" content="width=device-width, initial-scale=1"/><title>Beehive authentication</title><style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;padding:24px;background:#000;color:#fff;font-family:ui-sans-serif,system-ui,sans-serif;text-align:center}main{width:100%;max-width:560px}h1{margin:0 0 10px;font-size:28px;line-height:1.15;font-weight:650}p{margin:0;line-height:1.7;color:#a1a1aa;font-size:15px}.details{margin-top:16px;font-family:ui-monospace,monospace;font-size:13px;color:#a1a1aa;white-space:pre-wrap;word-break:break-word}</style></head><body><main><h1>Authentication</h1><p>` + html.EscapeString(message) + `</p>` + d + `</main></body></html>`
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprint(w, body)
}
