package core

import (
	"context"
	"fmt"
	"html"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
)

const (
	oauthCallbackBase  = 53700
	oauthCallbackCount = 10
	oauthCallbackPath  = "/callback"
)

type oauthCallbackCode struct {
	Code  string
	State string
}

type oauthCallbackResult struct {
	code *oauthCallbackCode
}

type oauthCallbackServer struct {
	port     uint16
	listener net.Listener
	server   *http.Server
	result   chan oauthCallbackResult
	once     sync.Once
}

func validateOAuthCallbackPort(port *uint16) error {
	if port != nil && *port == 0 {
		return fmt.Errorf("OAuth callbackPort must be between 1 and 65535")
	}
	return nil
}

func oauthRedirectURI(port uint16) string {
	return fmt.Sprintf("http://localhost:%d%s", port, oauthCallbackPath)
}

func oauthRedirectURIs(port *uint16) ([]string, error) {
	if err := validateOAuthCallbackPort(port); err != nil {
		return nil, err
	}
	ports := make([]uint16, 0, oauthCallbackCount)
	if port != nil {
		ports = append(ports, *port)
	} else {
		for offset := uint16(0); offset < oauthCallbackCount; offset++ {
			ports = append(ports, uint16(oauthCallbackBase)+offset)
		}
	}
	uris := make([]string, 0, len(ports))
	for _, candidate := range ports {
		uris = append(uris, oauthRedirectURI(candidate))
	}
	return uris, nil
}

func startOAuthCallbackServer(label string, callbackPort *uint16) (*oauthCallbackServer, error) {
	if err := validateOAuthCallbackPort(callbackPort); err != nil {
		return nil, err
	}
	host := os.Getenv("BEEHIVE_OAUTH_CALLBACK_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	ports := make([]uint16, 0, oauthCallbackCount)
	if callbackPort != nil {
		ports = append(ports, *callbackPort)
	} else {
		for offset := uint16(0); offset < oauthCallbackCount; offset++ {
			ports = append(ports, uint16(oauthCallbackBase)+offset)
		}
	}
	lastError := ""
	for _, port := range ports {
		listener, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
		if err != nil {
			lastError = fmt.Sprintf("port %d: %v", port, err)
			continue
		}
		callback := &oauthCallbackServer{port: port, listener: listener, result: make(chan oauthCallbackResult, 1)}
		mux := http.NewServeMux()
		mux.HandleFunc("/", callback.handle)
		callback.server = &http.Server{Handler: mux}
		go func() { _ = callback.server.Serve(listener) }()
		return callback, nil
	}
	if callbackPort != nil {
		return nil, fmt.Errorf("Could not start the OAuth callback server on registered port %d. Close other login attempts and retry. (%s; %s)", *callbackPort, label, lastError)
	}
	return nil, fmt.Errorf("Could not start the OAuth callback server: ports %d-%d are all in use. Close other login attempts and retry. (%s; %s)", oauthCallbackBase, oauthCallbackBase+oauthCallbackCount-1, label, lastError)
}

func (s *oauthCallbackServer) redirectURI() string { return oauthRedirectURI(s.port) }

func (s *oauthCallbackServer) settle(code *oauthCallbackCode) {
	s.once.Do(func() { s.result <- oauthCallbackResult{code: code} })
}

func (s *oauthCallbackServer) wait(ctx context.Context) (*oauthCallbackCode, error) {
	select {
	case result := <-s.result:
		return result.code, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *oauthCallbackServer) cancel() {
	s.settle(nil)
	_ = s.listener.Close()
}

func (s *oauthCallbackServer) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != oauthCallbackPath {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(oauthErrorPage("Beehive", "Callback route not found.")))
		return
	}
	query := r.URL.Query()
	if failures, ok := query["error"]; ok && len(failures) > 0 {
		s.settle(nil)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(oauthErrorPage("Beehive", "Beehive authentication failed. Error: "+failures[0])))
		return
	}
	code, state := query.Get("code"), query.Get("state")
	if code != "" && state != "" {
		s.settle(&oauthCallbackCode{Code: code, State: state})
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(oauthSuccessPage("Beehive authentication completed. You can close this window.")))
		return
	}
	s.settle(nil)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusBadRequest)
	_, _ = w.Write([]byte(oauthErrorPage("Beehive", "Missing code or state parameter.")))
}

func oauthRenderPage(title, message string) string {
	return fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>%s</title>
  <style>
    body { margin: 0; min-height: 100vh; display: flex; align-items: center;
           justify-content: center; padding: 24px; background: #000; color: #fff;
           font-family: ui-sans-serif, system-ui, sans-serif; text-align: center; }
    main { width: 100%%; max-width: 560px; }
    h1 { margin: 0 0 10px; font-size: 28px; line-height: 1.15; font-weight: 650; }
    p { margin: 0; line-height: 1.7; color: #a1a1aa; font-size: 15px; }
  </style>
</head>
<body>
  <main>
    <h1>Authentication</h1>
    <p>%s</p>
  </main>
</body>
</html>`, html.EscapeString(title), html.EscapeString(message))
}

func oauthSuccessPage(message string) string {
	return oauthRenderPage("Beehive authentication completed", message)
}

func oauthErrorPage(label, message string) string {
	return oauthRenderPage(label+" authentication failed", message)
}
