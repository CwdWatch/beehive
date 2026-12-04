package ai

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type ProviderHttpMethod string

const (
	ProviderHttpGet  ProviderHttpMethod = "GET"
	ProviderHttpPost ProviderHttpMethod = "POST"
)

type ProviderHttpRequest struct {
	Method          ProviderHttpMethod
	URL             string
	Headers         [][2]string
	Body            *string
	FollowRedirects bool
}
type ProviderHttpResponse struct {
	Status uint16
	Body   string
}

func (r ProviderHttpResponse) OK() bool { return r.Status >= 200 && r.Status < 300 }

type ProviderHttpErrorKind string

const (
	ProviderHttpTimeout ProviderHttpErrorKind = "timeout"
	ProviderHttpConnect ProviderHttpErrorKind = "connect"
	ProviderHttpDecode  ProviderHttpErrorKind = "decode"
)

type ProviderHttpError struct {
	Kind    ProviderHttpErrorKind
	Message string
}

func (e *ProviderHttpError) Error() string {
	if e.Kind == ProviderHttpTimeout {
		return "the request timed out"
	}
	return e.Message
}

type ProviderHttp interface {
	Request(context.Context, ProviderHttpRequest, uint64) (ProviderHttpResponse, error)
}
type ReqwestProviderHttp struct{ Client *http.Client }

func NewReqwestProviderHttp() *ReqwestProviderHttp {
	return &ReqwestProviderHttp{Client: &http.Client{}}
}
func (h *ReqwestProviderHttp) Request(parent context.Context, r ProviderHttpRequest, timeout uint64) (ProviderHttpResponse, error) {
	ctx, cancel := context.WithTimeout(parent, time.Duration(timeout)*time.Millisecond)
	defer cancel()
	client := h.Client
	if client == nil {
		client = http.DefaultClient
	}
	copyClient := *client
	copyClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if r.FollowRedirects && len(via) < 10 {
			return nil
		}
		return http.ErrUseLastResponse
	}
	var body io.Reader
	if r.Body != nil {
		body = strings.NewReader(*r.Body)
	}
	req, e := http.NewRequestWithContext(ctx, string(r.Method), r.URL, body)
	if e != nil {
		return ProviderHttpResponse{}, &ProviderHttpError{Kind: ProviderHttpConnect, Message: e.Error()}
	}
	for _, kv := range r.Headers {
		req.Header.Set(kv[0], kv[1])
	}
	resp, e := copyClient.Do(req)
	if e != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return ProviderHttpResponse{}, &ProviderHttpError{Kind: ProviderHttpTimeout}
		}
		return ProviderHttpResponse{}, &ProviderHttpError{Kind: ProviderHttpConnect, Message: e.Error()}
	}
	defer resp.Body.Close()
	data, e := io.ReadAll(resp.Body)
	if e != nil {
		return ProviderHttpResponse{}, &ProviderHttpError{Kind: ProviderHttpDecode, Message: e.Error()}
	}
	return ProviderHttpResponse{Status: uint16(resp.StatusCode), Body: string(data)}, nil
}
func ProviderHttpErrorf(kind ProviderHttpErrorKind, format string, args ...any) error {
	return &ProviderHttpError{Kind: kind, Message: fmt.Sprintf(format, args...)}
}
