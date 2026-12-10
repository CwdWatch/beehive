package ai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const providerReadTimeout = 600 * time.Second

var providerHeaderTimeout = providerReadTimeout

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
