package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const oauthRequestTimeout = 8 * time.Second

type OAuthHttpMethod uint8

const (
	OAuthHttpGet OAuthHttpMethod = iota
	OAuthHttpPost
)

type OAuthHttpRequest struct {
	Method  OAuthHttpMethod
	URL     string
	Headers [][2]string
	Body    *string
}
type OAuthHttpResponse struct {
	Status  uint16
	Headers [][2]string
	Body    string
}

func (r OAuthHttpResponse) Header(name string) *string {
	name = strings.ToLower(name)
	for _, h := range r.Headers {
		if h[0] == name {
			v := h[1]
			return &v
		}
	}
	return nil
}
func (r OAuthHttpResponse) ContentType() *string {
	h := r.Header("content-type")
	if h == nil {
		return nil
	}
	v := strings.ToLower(strings.TrimSpace(strings.SplitN(*h, ";", 2)[0]))
	return &v
}

type OAuthHttp interface {
	Request(context.Context, OAuthHttpRequest) (OAuthHttpResponse, error)
}
type ReqwestOAuthHttp struct{ Client *http.Client }

func NewReqwestOAuthHttp() *ReqwestOAuthHttp {
	return &ReqwestOAuthHttp{Client: &http.Client{Timeout: oauthRequestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (h *ReqwestOAuthHttp) Request(ctx context.Context, r OAuthHttpRequest) (OAuthHttpResponse, error) {
	method := http.MethodGet
	if r.Method == OAuthHttpPost {
		method = http.MethodPost
	}
	ctx, cancel := context.WithTimeout(ctx, oauthRequestTimeout)
	defer cancel()
	var body io.Reader
	if r.Body != nil {
		body = strings.NewReader(*r.Body)
	}
	req, e := http.NewRequestWithContext(ctx, method, r.URL, body)
	if e != nil {
		return OAuthHttpResponse{}, e
	}
	for _, v := range r.Headers {
		req.Header.Add(v[0], v[1])
	}
	client := h.Client
	if client == nil {
		client = NewReqwestOAuthHttp().Client
	}
	resp, e := client.Do(req)
	if e != nil {
		return OAuthHttpResponse{}, fmt.Errorf("%s %s failed: %w", method, r.URL, e)
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(resp.Body)
	if e != nil {
		return OAuthHttpResponse{}, fmt.Errorf("%s %s body read failed: %w", method, r.URL, e)
	}
	headers := make([][2]string, 0, len(resp.Header))
	for k, values := range resp.Header {
		for _, v := range values {
			headers = append(headers, [2]string{strings.ToLower(k), v})
		}
	}
	return OAuthHttpResponse{uint16(resp.StatusCode), headers, string(b)}, nil
}
