package ai

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
)

const CallbackHostEnv = CodexCallbackHostEnv
const CallbackPort = 53692
const CallbackPath = "/callback"
const AnthropicRedirectURI = "http://localhost:53692/callback"

type CallbackCode struct {
	Code  string
	State string
}

type AnthropicCallbackServer struct {
	listener net.Listener
	shared   *settleOnce[CallbackCode]
	state    string
	port     uint16
	close    sync.Once
	closeErr error
}

func StartAnthropicCallbackServer(state string) (*AnthropicCallbackServer, error) {
	host := os.Getenv(CallbackHostEnv)
	if host == "" {
		host = "127.0.0.1"
	}
	return BindAnthropicCallbackServer(host, CallbackPort, state)
}

func BindAnthropicCallbackServer(host string, port uint16, state string) (*AnthropicCallbackServer, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(port)))
	if err != nil {
		return nil, fmt.Errorf("port %d: %w", port, err)
	}
	server := &AnthropicCallbackServer{
		listener: listener,
		shared:   newSettleOnce[CallbackCode](),
		state:    state,
		port:     uint16(listener.Addr().(*net.TCPAddr).Port),
	}
	go server.accept()
	return server, nil
}

func (s *AnthropicCallbackServer) accept() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		go s.serve(conn)
	}
}

func (s *AnthropicCallbackServer) serve(conn net.Conn) {
	defer conn.Close()
	request, err := ReadRequestHead(conn)
	if err != nil {
		writeOAuthCallbackResponse(conn, http.StatusBadRequest, ErrorPage("Callback route not found.", nil))
		return
	}
	line := strings.SplitN(request, "\n", 2)[0]
	fields := strings.Fields(line)
	if len(fields) < 2 {
		writeOAuthCallbackResponse(conn, http.StatusBadRequest, ErrorPage("Callback route not found.", nil))
		return
	}
	target := fields[1]
	path := strings.SplitN(target, "?", 2)[0]
	if path != CallbackPath {
		writeOAuthCallbackResponse(conn, http.StatusNotFound, ErrorPage("Callback route not found.", nil))
		return
	}
	query := ""
	if _, raw, ok := strings.Cut(target, "?"); ok {
		query = raw
	}
	if oauthError := QueryParam(query, "error"); oauthError != nil {
		details := "Error: " + *oauthError
		writeOAuthCallbackResponse(conn, http.StatusBadRequest, ErrorPage("Anthropic authentication did not complete.", &details))
		return
	}
	code := QueryParam(query, "code")
	state := QueryParam(query, "state")
	if code == nil || state == nil || *code == "" {
		writeOAuthCallbackResponse(conn, http.StatusBadRequest, ErrorPage("Missing code or state parameter.", nil))
		return
	}
	if *state != s.state {
		writeOAuthCallbackResponse(conn, http.StatusBadRequest, ErrorPage("State mismatch.", nil))
		return
	}
	s.shared.Settle(&CallbackCode{Code: *code, State: *state})
	writeOAuthCallbackResponse(conn, http.StatusOK, SuccessPage("Anthropic authentication completed. You can close this window."))
}

func (s *AnthropicCallbackServer) Cancel() {
	if s != nil && s.shared != nil {
		s.shared.Settle(nil)
	}
}

func (s *AnthropicCallbackServer) Port() uint16 {
	if s == nil {
		return 0
	}
	return s.port
}

func (s *AnthropicCallbackServer) WaitForCode(ctx context.Context) (*CallbackCode, error) {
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

func (s *AnthropicCallbackServer) Close() error {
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
