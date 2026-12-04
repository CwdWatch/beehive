package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	PROBE_ERROR_TIMEOUT          = "verification-timeout"
	PROBE_ERROR_UNAUTHORIZED     = "http-unauthorized"
	PROBE_ERROR_NETWORK          = "network-unreachable"
	PROBE_ERROR_SERVER_REJECTED  = "server-rejected-handshake"
	PROBE_ERROR_HTTP             = "http-error"
	PROBE_ERROR_INVALID_RESPONSE = "invalid-response"
)
const defaultProbeTimeout = 15 * time.Second

var ErrProbeTimeout = errors.New(PROBE_ERROR_TIMEOUT)
var ErrProbeUnauthorized = errors.New(PROBE_ERROR_UNAUTHORIZED)
var ErrProbeNetwork = errors.New(PROBE_ERROR_NETWORK)
var ErrProbeRejected = errors.New(PROBE_ERROR_SERVER_REJECTED)
var ErrProbeHTTP = errors.New(PROBE_ERROR_HTTP)
var ErrProbeInvalidResponse = errors.New(PROBE_ERROR_INVALID_RESPONSE)

// ProbeMcpEndpoint performs an initialize/initialized/tools-list handshake without following redirects.
func ProbeMcpEndpoint(url, token string) (int, error) {
	client := &http.Client{Timeout: defaultProbeTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	call := func(body any, id int, session string) (int, string, map[string]any, error) {
		data, e := json.Marshal(body)
		if e != nil {
			return 0, "", nil, ErrProbeInvalidResponse
		}
		ctx, cancel := context.WithTimeout(context.Background(), defaultProbeTimeout)
		defer cancel()
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
		if e != nil {
			return 0, "", nil, ErrProbeInvalidResponse
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if session != "" {
			req.Header.Set("mcp-session-id", session)
		}
		resp, e := client.Do(req)
		if e != nil {
			if errors.Is(e, context.DeadlineExceeded) || strings.Contains(e.Error(), "timeout") {
				return 0, "", nil, ErrProbeTimeout
			}
			return 0, "", nil, ErrProbeNetwork
		}
		defer resp.Body.Close()
		b, e := io.ReadAll(resp.Body)
		if e != nil {
			return 0, "", nil, ErrProbeInvalidResponse
		}
		var v map[string]any
		if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
			for _, line := range strings.Split(string(b), "\n") {
				if d, ok := strings.CutPrefix(line, "data:"); ok {
					var candidate map[string]any
					if json.Unmarshal([]byte(strings.TrimSpace(d)), &candidate) == nil {
						v = candidate
					}
				}
			}
		} else {
			_ = json.Unmarshal(b, &v)
		}
		return resp.StatusCode, resp.Header.Get("mcp-session-id"), v, nil
	}
	rpc := func(method string, id int, params any) map[string]any {
		return map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	}
	status, sid, v, e := call(rpc("initialize", 1, map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "beehive", "version": "mcp-verify"}}), 1, "")
	if e != nil {
		return 0, e
	}
	if status == 401 || status == 403 {
		return 0, ErrProbeUnauthorized
	}
	if status < 200 || status >= 300 {
		return 0, ErrProbeHTTP
	}
	if v == nil {
		return 0, ErrProbeInvalidResponse
	}
	if _, ok := v["error"]; ok {
		return 0, ErrProbeRejected
	}
	status, _, _, e = call(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized", "params": map[string]any{}}, 0, sid)
	if e != nil {
		return 0, e
	}
	if status == 401 || status == 403 {
		return 0, ErrProbeUnauthorized
	}
	status, _, v, e = call(rpc("tools/list", 2, map[string]any{"cursor": nil}), 2, sid)
	if e != nil {
		return 0, e
	}
	if status == 401 || status == 403 {
		return 0, ErrProbeUnauthorized
	}
	if status < 200 || status >= 300 {
		return 0, ErrProbeHTTP
	}
	if v == nil {
		return 0, ErrProbeInvalidResponse
	}
	if _, ok := v["error"]; ok {
		return 0, ErrProbeRejected
	}
	result, _ := v["result"].(map[string]any)
	tools, _ := result["tools"].([]any)
	_ = fmt.Sprintf("%d", len(tools))
	return len(tools), nil
}
