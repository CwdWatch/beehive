package ai

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
)

const CodexCallbackHostEnv = "BEEHIVE_OAUTH_CALLBACK_HOST"
const CodexCallbackPort = 1455
const CodexCallbackPath = "/auth/callback"

type CodexCallbackCode struct{ Code string }
type CodexCallbackServer struct {
	listener net.Listener
	shared   *settleOnce[CodexCallbackCode]
	state    string
	port     uint16
	close    sync.Once
	closeErr error
}

func StartCodexCallbackServer(state string) *CodexCallbackServer {
	host := os.Getenv(CodexCallbackHostEnv)
	if host == "" {
		host = "127.0.0.1"
	}
	server, err := BindCodexCallbackServer(host, CodexCallbackPort, state)
	if err != nil {
		return DeadCodexCallbackServer()
	}
	return server
}

func BindCodexCallbackServer(host string, port uint16, state string) (*CodexCallbackServer, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(port)))
	if err != nil {
		return nil, fmt.Errorf("port %d: %w", port, err)
	}
	boundPort := uint16(listener.Addr().(*net.TCPAddr).Port)
	server := &CodexCallbackServer{
		listener: listener,
		shared:   newSettleOnce[CodexCallbackCode](),
		state:    state,
		port:     boundPort,
	}
	go server.accept()
	return server, nil
}

func DeadCodexCallbackServer() *CodexCallbackServer { return &CodexCallbackServer{} }

func (s *CodexCallbackServer) Port() *uint16 {
	if s == nil || s.listener == nil {
		return nil
	}
	port := s.port
	return &port
}

func (s *CodexCallbackServer) WaitForCode(ctx context.Context) (*CodexCallbackCode, error) {
	if s == nil || s.shared == nil {
		return nil, nil
	}
	select {
	case <-s.shared.changed:
		return s.shared.Wait(), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *CodexCallbackServer) Cancel() {
	if s != nil && s.shared != nil {
		s.shared.Settle(nil)
	}
}

func (s *CodexCallbackServer) Close() error {
	if s == nil || s.listener == nil {
		return nil
	}
	s.close.Do(func() {
		s.closeErr = s.listener.Close()
		if errors.Is(s.closeErr, net.ErrClosed) {
			s.closeErr = nil
		}
	})
	return s.closeErr
}

func (s *CodexCallbackServer) accept() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		go s.serve(conn)
	}
}

func (s *CodexCallbackServer) serve(conn net.Conn) {
	defer conn.Close()
	query, ok := oauthCallbackQuery(conn, CodexCallbackPath)
	if !ok {
		return
	}
	state := QueryParam(query, "state")
	if state == nil || *state != s.state {
		writeOAuthCallbackResponse(conn, http.StatusBadRequest, ErrorPage("State mismatch.", nil))
		return
	}
	code := QueryParam(query, "code")
	if code == nil || *code == "" {
		writeOAuthCallbackResponse(conn, http.StatusBadRequest, ErrorPage("Missing authorization code.", nil))
		return
	}
	s.shared.Settle(&CodexCallbackCode{Code: *code})
	writeOAuthCallbackResponse(conn, http.StatusOK, SuccessPage("OpenAI authentication completed. You can close this window."))
}

func oauthCallbackQuery(conn net.Conn, callbackPath string) (string, bool) {
	request, err := ReadRequestHead(conn)
	if err != nil {
		writeOAuthCallbackResponse(conn, http.StatusBadRequest, ErrorPage("Callback route not found.", nil))
		return "", false
	}
	line := strings.SplitN(request, "\n", 2)[0]
	fields := strings.Fields(line)
	if len(fields) < 2 {
		writeOAuthCallbackResponse(conn, http.StatusBadRequest, ErrorPage("Callback route not found.", nil))
		return "", false
	}
	target := fields[1]
	path := strings.SplitN(target, "?", 2)[0]
	if path != callbackPath {
		writeOAuthCallbackResponse(conn, http.StatusNotFound, ErrorPage("Callback route not found.", nil))
		return "", false
	}
	query := ""
	if _, raw, ok := strings.Cut(target, "?"); ok {
		query = raw
	}
	return query, true
}

func writeOAuthCallbackResponse(conn net.Conn, status int, body string) {
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nContent-Type: text/html; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", status, http.StatusText(status), len([]byte(body)), body)
}

func CodexCallbackQuery(raw string) url.Values {
	values, _ := url.ParseQuery(raw)
	return values
}
