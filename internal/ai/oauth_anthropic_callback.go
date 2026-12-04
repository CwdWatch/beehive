package ai

import (
	"context"
	"fmt"
	"net"
	"net/http"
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
	result   chan *CallbackCode
	once     sync.Once
}

func StartAnthropicCallbackServer(state string) (*AnthropicCallbackServer, error) {
	host := "127.0.0.1"
	return BindAnthropicCallbackServer(host, CallbackPort, state)
}
func BindAnthropicCallbackServer(host string, port uint16, state string) (*AnthropicCallbackServer, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprint(port)))
	if err != nil {
		return nil, fmt.Errorf("port %d: %w", port, err)
	}
	result := make(chan *CallbackCode, 1)
	mux := http.NewServeMux()
	s := &AnthropicCallbackServer{listener: ln, result: result}
	mux.HandleFunc(CallbackPath, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		msg := ""
		status := http.StatusBadRequest
		var code *CallbackCode
		if q.Get("error") != "" {
			msg = "Anthropic authentication did not complete."
		} else if q.Get("code") == "" || q.Get("state") == "" {
			msg = "Missing code or state parameter."
		} else if q.Get("state") != state {
			msg = "State mismatch."
		} else {
			msg = "Anthropic authentication completed. You can close this window."
			status = http.StatusOK
			code = &CallbackCode{Code: q.Get("code"), State: q.Get("state")}
		}
		s.once.Do(func() {
			if code != nil {
				result <- code
			}
		})
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, msg)
	})
	s.server = &http.Server{Handler: mux}
	go func() { _ = s.server.Serve(ln) }()
	return s, nil
}
func (s *AnthropicCallbackServer) WaitForCode(ctx context.Context) (*CallbackCode, error) {
	select {
	case c := <-s.result:
		return c, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (s *AnthropicCallbackServer) Close() error { return s.server.Close() }
