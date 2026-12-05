package ai

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/http2"
)

type BedrockTransport string

const (
	BedrockHTTP1Handler BedrockTransport = "http1"
	BedrockH2Cleartext  BedrockTransport = "h2c"
	BedrockH2TLSALPN    BedrockTransport = "h2-tls"
)

func selectBedrockTransport(scheme string, forceHTTP1, proxyConfigured bool) BedrockTransport {
	if forceHTTP1 || proxyConfigured {
		return BedrockHTTP1Handler
	}
	if strings.EqualFold(scheme, "https") {
		return BedrockH2TLSALPN
	}
	return BedrockH2Cleartext
}

type BedrockH2Error struct {
	Phase     string
	Kind      string
	Cause     error
	TimeoutMS uint64
	Authority string
}

func (e *BedrockH2Error) Error() string {
	switch e.Kind {
	case "timeout":
		return fmt.Sprintf("request exceeded the %dms timeout", e.TimeoutMS)
	case "aborted":
		return "request aborted"
	case "connect-refused":
		return fmt.Sprintf("connect ECONNREFUSED %s", e.Authority)
	case "session-closed":
		return fmt.Sprintf("Session closed with error code %s", e.Cause)
	case "stream-reset":
		return fmt.Sprintf("Stream closed with error code %s", e.Cause)
	case "protocol":
		return "Protocol error"
	case "canceled":
		return "The pending stream has been canceled"
	default:
		if e.Cause != nil {
			return e.Cause.Error()
		}
		return "HTTP/2 request failed"
	}
}
func (e *BedrockH2Error) Unwrap() error { return e.Cause }

type H2RequestOptions struct {
	URL       string
	Headers   [][2]string
	Body      []byte
	Signal    context.Context
	TimeoutMS *uint64
}
type H2Response struct {
	Status    int
	Headers   map[string]string
	body      io.ReadCloser
	transport *http2.Transport
	cancel    context.CancelFunc
	ctx       context.Context
	authority string
}

func (r *H2Response) NextBytes() ([]byte, error) {
	if r.ctx.Err() != nil {
		return nil, &BedrockH2Error{Phase: "mid-body", Kind: "aborted", Cause: r.ctx.Err(), Authority: r.authority}
	}
	buffer := make([]byte, 32*1024)
	n, err := r.body.Read(buffer)
	if n > 0 {
		return buffer[:n], nil
	}
	if errors.Is(err, io.EOF) {
		return nil, nil
	}
	if err != nil {
		return nil, classifyBedrockH2Error(err, "mid-body", r.authority)
	}
	return []byte{}, nil
}
func (r *H2Response) ReadAllText() (string, error) {
	var body bytes.Buffer
	for {
		chunk, err := r.NextBytes()
		if err != nil {
			return "", err
		}
		if chunk == nil {
			break
		}
		body.Write(chunk)
	}
	return body.String(), nil
}
func (r *H2Response) Close() error {
	err := r.body.Close()
	r.cancel()
	r.transport.CloseIdleConnections()
	return err
}

func sendBedrockH2(options H2RequestOptions) (*H2Response, error) {
	parsed, err := url.Parse(options.URL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("Invalid Bedrock endpoint: %s", options.URL)
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return nil, fmt.Errorf("Invalid Bedrock endpoint: %s", options.URL)
	}
	authority := parsed.Host
	if _, _, err := net.SplitHostPort(authority); err != nil {
		authority = net.JoinHostPort(parsed.Hostname(), defaultBedrockPort(parsed.Scheme))
	}
	parent := options.Signal
	if parent == nil {
		parent = context.Background()
	}
	if parent.Err() != nil {
		return nil, &BedrockH2Error{Phase: "request", Kind: "aborted", Cause: parent.Err(), Authority: authority}
	}
	ctx, cancel := context.WithCancel(parent)
	config := &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2"}}
	transport := &http2.Transport{AllowHTTP: true, TLSClientConfig: config, DialTLSContext: func(ctx context.Context, network, addr string, tlsConfig *tls.Config) (net.Conn, error) {
		if parsed.Scheme == "http" {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}
		if tlsConfig == nil {
			tlsConfig = config
		}
		clone := tlsConfig.Clone()
		if clone.ServerName == "" {
			clone.ServerName = parsed.Hostname()
		}
		if len(clone.NextProtos) == 0 {
			clone.NextProtos = []string{"h2"}
		}
		return (&tls.Dialer{NetDialer: &net.Dialer{}, Config: clone}).DialContext(ctx, network, addr)
	}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, parsed.String(), bytes.NewReader(options.Body))
	if err != nil {
		cancel()
		return nil, fmt.Errorf("Invalid Bedrock request: %w", err)
	}
	for _, header := range options.Headers {
		request.Header.Set(header[0], header[1])
	}
	result := make(chan struct {
		response *http.Response
		err      error
	}, 1)
	go func() {
		response, err := transport.RoundTrip(request)
		result <- struct {
			response *http.Response
			err      error
		}{response, err}
	}()
	var timeout *time.Timer
	var timeoutC <-chan time.Time
	if options.TimeoutMS != nil {
		timeout = time.NewTimer(time.Duration(*options.TimeoutMS) * time.Millisecond)
		timeoutC = timeout.C
		defer timeout.Stop()
	}
	select {
	case completed := <-result:
		if completed.err != nil {
			cancel()
			transport.CloseIdleConnections()
			return nil, classifyBedrockH2Error(completed.err, "request", authority)
		}
		headers := make(map[string]string, len(completed.response.Header))
		for key, values := range completed.response.Header {
			if len(values) > 0 {
				headers[strings.ToLower(key)] = values[0]
			}
		}
		return &H2Response{Status: completed.response.StatusCode, Headers: headers, body: completed.response.Body, transport: transport, cancel: cancel, ctx: ctx, authority: authority}, nil
	case <-timeoutC:
		cancel()
		transport.CloseIdleConnections()
		return nil, &BedrockH2Error{Phase: "request", Kind: "timeout", TimeoutMS: *options.TimeoutMS, Authority: authority}
	case <-parent.Done():
		cancel()
		transport.CloseIdleConnections()
		return nil, &BedrockH2Error{Phase: "request", Kind: "aborted", Cause: parent.Err(), Authority: authority}
	}
}
func defaultBedrockPort(scheme string) string {
	if scheme == "https" {
		return "443"
	}
	return "80"
}
func classifyBedrockH2Error(err error, phase, authority string) error {
	if errors.Is(err, context.Canceled) {
		return &BedrockH2Error{Phase: phase, Kind: "aborted", Cause: err, Authority: authority}
	}
	var netErr *net.OpError
	if errors.As(err, &netErr) {
		if errors.Is(netErr.Err, syscall.ECONNREFUSED) {
			return &BedrockH2Error{Phase: phase, Kind: "connect-refused", Cause: err, Authority: authority}
		}
		return &BedrockH2Error{Phase: phase, Kind: "canceled", Cause: err, Authority: authority}
	}
	var goaway http2.GoAwayError
	if errors.As(err, &goaway) {
		return &BedrockH2Error{Phase: phase, Kind: "session-closed", Cause: fmt.Errorf("%d", goaway.ErrCode), Authority: authority}
	}
	var goawayPointer *http2.GoAwayError
	if errors.As(err, &goawayPointer) {
		return &BedrockH2Error{Phase: phase, Kind: "session-closed", Cause: fmt.Errorf("%d", goawayPointer.ErrCode), Authority: authority}
	}
	var stream http2.StreamError
	if errors.As(err, &stream) {
		return &BedrockH2Error{Phase: phase, Kind: "stream-reset", Cause: fmt.Errorf("%s", bedrockNGHTTP2CodeName(stream.Code)), Authority: authority}
	}
	var streamPointer *http2.StreamError
	if errors.As(err, &streamPointer) {
		return &BedrockH2Error{Phase: phase, Kind: "stream-reset", Cause: fmt.Errorf("%s", bedrockNGHTTP2CodeName(streamPointer.Code)), Authority: authority}
	}
	var connection http2.ConnectionError
	if errors.As(err, &connection) {
		return &BedrockH2Error{Phase: phase, Kind: "protocol", Cause: err, Authority: authority}
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return &BedrockH2Error{Phase: phase, Kind: "canceled", Cause: err, Authority: authority}
	}
	return &BedrockH2Error{Phase: phase, Kind: "protocol", Cause: err, Authority: authority}
}
func bedrockNGHTTP2CodeName(code http2.ErrCode) string {
	switch code {
	case http2.ErrCodeNo:
		return "NGHTTP2_NO_ERROR"
	case http2.ErrCodeProtocol:
		return "NGHTTP2_PROTOCOL_ERROR"
	case http2.ErrCodeInternal:
		return "NGHTTP2_INTERNAL_ERROR"
	case http2.ErrCodeFlowControl:
		return "NGHTTP2_FLOW_CONTROL_ERROR"
	case http2.ErrCodeSettingsTimeout:
		return "NGHTTP2_SETTINGS_TIMEOUT"
	case http2.ErrCodeStreamClosed:
		return "NGHTTP2_STREAM_CLOSED"
	case http2.ErrCodeFrameSize:
		return "NGHTTP2_FRAME_SIZE_ERROR"
	case http2.ErrCodeRefusedStream:
		return "NGHTTP2_REFUSED_STREAM"
	case http2.ErrCodeCancel:
		return "NGHTTP2_CANCEL"
	case http2.ErrCodeCompression:
		return "NGHTTP2_COMPRESSION_ERROR"
	case http2.ErrCodeConnect:
		return "NGHTTP2_CONNECT_ERROR"
	case http2.ErrCodeEnhanceYourCalm:
		return "NGHTTP2_ENHANCE_YOUR_CALM"
	case http2.ErrCodeInadequateSecurity:
		return "NGHTTP2_INADEQUATE_SECURITY"
	case http2.ErrCodeHTTP11Required:
		return "NGHTTP2_HTTP_1_1_REQUIRED"
	default:
		return fmt.Sprintf("NGHTTP2_UNKNOWN_%d", uint32(code))
	}
}
