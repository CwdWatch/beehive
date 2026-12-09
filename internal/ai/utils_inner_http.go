package ai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const providerReadTimeout = 600 * time.Second

var providerHeaderTimeout = providerReadTimeout

var (
	providerHTTP1Once sync.Once
	providerHTTP1     *http.Client
	providerH2Once    sync.Once
	providerH2        *http.Client
)

type cancelResponseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelResponseBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

// doProviderRequest bounds the wait for response headers without limiting the stream lifetime.
func doProviderRequest(request *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(request.Context())
	timeoutDone := make(chan struct{})
	timer := time.AfterFunc(providerHeaderTimeout, func() { cancel(); close(timeoutDone) })
	response, err := http.DefaultClient.Do(request.WithContext(ctx))
	timedOut := !timer.Stop()
	if timedOut {
		<-timeoutDone
	}
	if timedOut && request.Context().Err() == nil {
		if response != nil {
			_ = response.Body.Close()
		}
		cancel()
		return nil, fmt.Errorf("provider response headers timed out after %s", providerHeaderTimeout)
	}
	if err != nil {
		cancel()
		return nil, err
	}
	response.Body = &cancelResponseBody{ReadCloser: response.Body, cancel: cancel}
	return response, nil
}

type HTTPTransport uint8

const (
	HTTPTransport1 HTTPTransport = iota
	HTTPTransportH2ALPN
)

func providerClient(transport HTTPTransport) *http.Client {
	if transport == HTTPTransportH2ALPN {
		providerH2Once.Do(func() {
			dialer := &net.Dialer{KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: 30 * time.Second, Interval: 10 * time.Second, Count: 3}}
			providerH2 = &http.Client{Transport: &http.Transport{
				Proxy:             http.ProxyFromEnvironment,
				DialContext:       dialer.DialContext,
				TLSClientConfig:   tlsConfig([]string{"h2", "http/1.1"}),
				ForceAttemptHTTP2: true,
				IdleConnTimeout:   90 * time.Second,
			}}
		})
		return providerH2
	}
	providerHTTP1Once.Do(func() {
		dialer := &net.Dialer{KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: 30 * time.Second, Interval: 10 * time.Second, Count: 3}}
		providerHTTP1 = &http.Client{Transport: &http.Transport{
			Proxy:           http.ProxyFromEnvironment,
			DialContext:     dialer.DialContext,
			TLSClientConfig: tlsConfig([]string{"http/1.1"}),
			IdleConnTimeout: 90 * time.Second,
		}}
	})
	return providerHTTP1
}

// HttpResponse is an opened provider response with its headers and streaming body.
type HttpResponse struct {
	Status  uint16
	Headers map[string]string

	body        io.ReadCloser
	ctx         context.Context
	cancel      context.CancelFunc
	connection  ConnectionErrorProfile
	utf8Tail    []byte
	eof         bool
	pendingErr  error
	readTimeout time.Duration
}

// NextBytes reads the next non-empty body chunk. The boolean is false at end of stream.
func (r *HttpResponse) NextBytes() ([]byte, bool, error) {
	for {
		if r.ctx.Err() != nil {
			return nil, false, &ProviderError{Kind: "aborted"}
		}
		if r.pendingErr != nil {
			err := r.pendingErr
			r.pendingErr = nil
			if errors.Is(err, io.EOF) {
				r.eof = true
				continue
			}
			return nil, false, r.bodyError(err)
		}
		if r.eof {
			return nil, false, nil
		}
		chunk, err := r.readChunk()
		if r.ctx.Err() != nil {
			return nil, false, &ProviderError{Kind: "aborted"}
		}
		if len(chunk) > 0 {
			if err != nil {
				r.pendingErr = err
			}
			return chunk, true, nil
		}
		if errors.Is(err, io.EOF) {
			r.eof = true
			continue
		}
		if err != nil {
			return nil, false, r.bodyError(err)
		}
	}
}

type bodyReadResult struct {
	chunk []byte
	err   error
}

func (r *HttpResponse) readChunk() ([]byte, error) {
	result := make(chan bodyReadResult, 1)
	go func() {
		buffer := make([]byte, 32*1024)
		n, err := r.body.Read(buffer)
		result <- bodyReadResult{chunk: buffer[:n], err: err}
	}()
	timer := time.NewTimer(r.readTimeout)
	defer timer.Stop()
	select {
	case <-r.ctx.Done():
		_ = r.body.Close()
		return nil, r.ctx.Err()
	case <-timer.C:
		_ = r.body.Close()
		return nil, fmt.Errorf("provider response body read timed out after %s", r.readTimeout)
	case read := <-result:
		return read.chunk, read.err
	}
}

func (r *HttpResponse) bodyError(err error) error {
	if r.connection.Kind == "aws_http2" {
		failure := ClassifyH2ErrorChain(err)
		var kind string
		switch failure.Kind {
		case H2FailureStreamReset:
			kind = "stream_reset"
		case H2FailureSessionClosed:
			kind = "session_closed"
		case H2FailureCanceled:
			kind = "canceled"
		default:
			kind = "protocol"
		}
		streamFailure := &StreamFailureH2Failure{Kind: kind, Nghttp2Code: failure.Nghttp2Code, Code: failure.Code}
		return &ProviderError{Kind: "connection", Connection: &ProviderConnectionError{
			Kind:    ConnectionErrorKind{Kind: "h2_mid_stream", H2: streamFailure},
			Profile: r.connection,
			Cause:   err.Error(),
		}}
	}
	status := r.Status
	return &ProviderError{Kind: "http", HTTP: &StreamFailureProviderHttpError{
		Message: fmt.Sprintf("Failed to read provider response body: %v", err),
		Status:  &status,
		Headers: r.Headers,
	}}
}

// NextText reads the next body text chunk, retaining a split UTF-8 character until it completes.
func (r *HttpResponse) NextText() (string, bool, error) {
	for {
		chunk, ok, err := r.NextBytes()
		if err != nil || !ok {
			if err != nil {
				return "", false, err
			}
			if len(r.utf8Tail) == 0 {
				return "", false, nil
			}
			text := strings.ToValidUTF8(string(r.utf8Tail), "�")
			r.utf8Tail = nil
			return text, true, nil
		}
		r.utf8Tail = append(r.utf8Tail, chunk...)
		if utf8.Valid(r.utf8Tail) {
			text := string(r.utf8Tail)
			r.utf8Tail = nil
			if text != "" {
				return text, true, nil
			}
			continue
		}
		for i := 0; i < len(r.utf8Tail); {
			if !utf8.FullRune(r.utf8Tail[i:]) {
				text := string(r.utf8Tail[:i])
				r.utf8Tail = append([]byte(nil), r.utf8Tail[i:]...)
				if text != "" {
					return text, true, nil
				}
				break
			}
			_, size := utf8.DecodeRune(r.utf8Tail[i:])
			if size == 1 && r.utf8Tail[i] >= utf8.RuneSelf {
				text := strings.ToValidUTF8(string(r.utf8Tail), "�")
				r.utf8Tail = nil
				return text, true, nil
			}
			i += size
		}
	}
}

// ReadAllText reads the entire response body as text.
func (r *HttpResponse) ReadAllText() (string, error) {
	var out strings.Builder
	for {
		chunk, ok, err := r.NextText()
		if err != nil {
			return "", err
		}
		if !ok {
			return out.String(), nil
		}
		out.WriteString(chunk)
	}
}

// Close releases the response body and its request context.
func (r *HttpResponse) Close() error {
	err := r.body.Close()
	if r.cancel != nil {
		r.cancel()
	}
	return err
}

// RequestOptions configures one streaming provider HTTP request.
type RequestOptions struct {
	Method     string
	URL        string
	Headers    [][2]string
	Body       *string
	Context    context.Context
	TimeoutMS  *uint64
	Connection ConnectionErrorProfile
	Transport  HTTPTransport
}

// NewRequestOptions returns request options with the SDK connection profile and HTTP/1.1 transport.
func NewRequestOptions(method, url string) RequestOptions {
	return RequestOptions{Method: method, URL: url, Connection: ConnectionErrorProfile{Kind: "sdk"}, Transport: HTTPTransport1}
}

// Send issues one request and returns its streaming response. Retry policy belongs to the caller.
func Send(options RequestOptions) (*HttpResponse, error) {
	parent := options.Context
	if parent == nil {
		parent = context.Background()
	}
	if parent.Err() != nil {
		return nil, &ProviderError{Kind: "aborted"}
	}
	if options.Connection.Kind == "" {
		options.Connection.Kind = "sdk"
	}
	ctx, cancel := context.WithCancel(parent)
	var requestBody io.Reader
	if options.Body != nil {
		requestBody = strings.NewReader(*options.Body)
	}
	request, err := http.NewRequestWithContext(ctx, options.Method, options.URL, requestBody)
	if err != nil {
		cancel()
		return nil, connectionProviderError(options.Connection, ConnectionErrorKind{Kind: "reset"}, err.Error())
	}
	for _, header := range options.Headers {
		request.Header.Add(header[0], header[1])
	}
	if options.Body != nil && !hasContentType(options.Headers) {
		request.Header.Set("Content-Type", "application/json")
	}

	var timedOut atomic.Bool
	var timeoutTimer *time.Timer
	var timeoutDone chan struct{}
	if options.TimeoutMS != nil {
		timeoutDone = make(chan struct{})
		timeoutTimer = time.AfterFunc(millisecondsDuration(*options.TimeoutMS), func() {
			timedOut.Store(true)
			cancel()
			close(timeoutDone)
		})
	}
	response, err := providerClient(options.Transport).Do(request)
	if timeoutTimer != nil && !timeoutTimer.Stop() {
		<-timeoutDone
	}
	if err != nil {
		cancel()
		if parent.Err() != nil {
			return nil, &ProviderError{Kind: "aborted"}
		}
		if timedOut.Load() {
			return nil, connectionProviderError(options.Connection, ConnectionErrorKind{Kind: "timeout"}, fmt.Sprintf("request exceeded the %dms timeout", *options.TimeoutMS))
		}
		return nil, classifyRequestError(options.Connection, err)
	}
	if timedOut.Load() {
		_ = response.Body.Close()
		cancel()
		return nil, connectionProviderError(options.Connection, ConnectionErrorKind{Kind: "timeout"}, fmt.Sprintf("request exceeded the %dms timeout", *options.TimeoutMS))
	}
	status := uint16(response.StatusCode)
	headers := make(map[string]string, len(response.Header))
	for name, values := range response.Header {
		headers[strings.ToLower(name)] = strings.Join(values, ", ")
	}
	return &HttpResponse{Status: status, Headers: headers, body: response.Body, ctx: ctx, cancel: cancel, connection: options.Connection, readTimeout: providerReadTimeout}, nil
}

func hasContentType(headers [][2]string) bool {
	for _, header := range headers {
		if strings.EqualFold(header[0], "content-type") {
			return true
		}
	}
	return false
}

func millisecondsDuration(ms uint64) time.Duration {
	maxMS := uint64(math.MaxInt64 / int64(time.Millisecond))
	if ms > maxMS {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(ms) * time.Millisecond
}

func classifyRequestError(profile ConnectionErrorProfile, err error) *ProviderError {
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return connectionProviderError(profile, ConnectionErrorKind{Kind: "timeout"}, err.Error())
	}
	var operationError *net.OpError
	if errors.As(err, &operationError) && operationError.Op == "dial" {
		return connectionProviderError(profile, ConnectionErrorKind{Kind: "connect"}, err.Error())
	}
	if profile.Kind == "aws_http2" {
		failure := ClassifyH2ErrorChain(err)
		kind := "protocol"
		switch failure.Kind {
		case H2FailureStreamReset:
			kind = "stream_reset"
		case H2FailureSessionClosed:
			kind = "session_closed"
		case H2FailureCanceled:
			kind = "canceled"
		}
		return connectionProviderError(profile, ConnectionErrorKind{Kind: "h2_request", H2: &StreamFailureH2Failure{Kind: kind, Nghttp2Code: failure.Nghttp2Code, Code: failure.Code}}, err.Error())
	}
	return connectionProviderError(profile, ConnectionErrorKind{Kind: "reset"}, err.Error())
}

func connectionProviderError(profile ConnectionErrorProfile, kind ConnectionErrorKind, cause string) *ProviderError {
	return &ProviderError{Kind: "connection", Connection: &ProviderConnectionError{Kind: kind, Profile: profile, Cause: cause}}
}
