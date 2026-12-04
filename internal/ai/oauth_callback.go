package ai

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
)

const CodexCallbackHostEnv = "BEEHIVE_OAUTH_CALLBACK_HOST"
const CodexCallbackPort = 1455
const CodexCallbackPath = "/auth/callback"

type CodexCallbackCode struct{ Code string }
type CodexCallbackServer struct {
	listener net.Listener
	server   *http.Server
	result   chan *CodexCallbackCode
	port     uint16
	once     sync.Once
}

func StartCodexCallbackServer(state string) *CodexCallbackServer {
	host := os.Getenv(CodexCallbackHostEnv)
	if host == "" {
		host = "127.0.0.1"
	}
	s, err := BindCodexCallbackServer(host, CodexCallbackPort, state)
	if err != nil {
		return DeadCodexCallbackServer()
	}
	return s
}
func BindCodexCallbackServer(host string, port uint16, state string) (*CodexCallbackServer, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(port)))
	if err != nil {
		return nil, fmt.Errorf("port %d: %w", port, err)
	}
	result := make(chan *CodexCallbackCode, 1)
	s := &CodexCallbackServer{listener: ln, result: result, port: uint16(ln.Addr().(*net.TCPAddr).Port)}
	mux := http.NewServeMux()
	mux.HandleFunc(CodexCallbackPath, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		c := q.Get("code")
		if q.Get("error") != "" || c == "" || q.Get("state") != state {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, "Authentication did not complete.")
			return
		}
		s.once.Do(func() { result <- &CodexCallbackCode{Code: c} })
		_, _ = fmt.Fprint(w, "Authentication completed. You can close this window.")
	})
	s.server = &http.Server{Handler: mux}
	go func() { _ = s.server.Serve(ln) }()
	return s, nil
}
func DeadCodexCallbackServer() *CodexCallbackServer { return &CodexCallbackServer{} }
func (s *CodexCallbackServer) Port() *uint16 {
	if s == nil || s.listener == nil {
		return nil
	}
	p := s.port
	return &p
}
func (s *CodexCallbackServer) WaitForCode(ctx context.Context) (*CodexCallbackCode, error) {
	if s == nil || s.result == nil {
		return nil, nil
	}
	select {
	case c := <-s.result:
		return c, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (s *CodexCallbackServer) Close() error {
	if s == nil || s.server == nil {
		return nil
	}
	return s.server.Close()
}
func CodexCallbackQuery(raw string) url.Values { v, _ := url.ParseQuery(raw); return v }
