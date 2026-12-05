package ai

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type CodexHttpResponse struct {
	Status uint16
	Body   string
}

func (r CodexHttpResponse) OK() bool { return r.Status >= 200 && r.Status < 300 }

type CodexHttp interface {
	PostForm(ctx context.Context, url, body string, timeoutMS uint64) (CodexHttpResponse, error)
}
type ReqwestCodexHttp struct{ Client *http.Client }

func NewReqwestCodexHttp() *ReqwestCodexHttp { return &ReqwestCodexHttp{Client: NewHTTPClient()} }
func (h *ReqwestCodexHttp) PostForm(parent context.Context, url, body string, timeoutMS uint64) (CodexHttpResponse, error) {
	ctx, cancel := context.WithTimeout(parent, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		return CodexHttpResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := h.Client
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return CodexHttpResponse{}, fmt.Errorf("the token request timed out")
		}
		return CodexHttpResponse{}, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return CodexHttpResponse{}, err
	}
	return CodexHttpResponse{Status: uint16(res.StatusCode), Body: string(data)}, nil
}
