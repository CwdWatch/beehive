package ai

import (
	"bufio"
	"html"
	"net"
	"net/url"
	"strings"
	"sync"
)

type settleOnce[T any] struct {
	mu      sync.Mutex
	settled bool
	value   *T
	changed chan struct{}
}

func newSettleOnce[T any]() *settleOnce[T] { return &settleOnce[T]{changed: make(chan struct{})} }
func (s *settleOnce[T]) Settle(v *T) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled {
		return
	}
	s.settled = true
	s.value = v
	close(s.changed)
}
func (s *settleOnce[T]) Wait() *T { <-s.changed; s.mu.Lock(); defer s.mu.Unlock(); return s.value }
func ReadRequestHead(conn net.Conn) (string, error) {
	reader := bufio.NewReader(conn)
	var b strings.Builder
	for b.Len() < 8192 {
		line, err := reader.ReadString('\n')
		b.WriteString(line)
		if strings.HasSuffix(b.String(), "\r\n\r\n") || strings.HasSuffix(b.String(), "\n\n") {
			return b.String(), nil
		}
		if err != nil {
			return b.String(), err
		}
	}
	return b.String(), nil
}
func QueryParam(query, name string) *string {
	for _, pair := range strings.Split(query, "&") {
		if pair == "" {
			continue
		}
		kv := strings.SplitN(pair, "=", 2)
		key, _ := url.QueryUnescape(kv[0])
		if key == name {
			v := ""
			if len(kv) > 1 {
				v, _ = url.QueryUnescape(kv[1])
			}
			return &v
		}
	}
	return nil
}
func RenderOAuthPage(title, message string, details *string) string {
	d := ""
	if details != nil {
		d = `    <div class="details">` + html.EscapeString(*details) + `</div>` + "\n"
	}
	return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>` + html.EscapeString(title) + `</title>
</head>
<body>
  <main>
    <h1>Authentication</h1>
    <p>` + html.EscapeString(message) + `</p>
` + d + `  </main>
</body>
</html>`
}
func SuccessPage(message string) string {
	return RenderOAuthPage("Beehive authentication completed", message, nil)
}
func ErrorPage(message string, details *string) string {
	return RenderOAuthPage("Beehive authentication failed", message, details)
}
func ParseAuthorizationInput(input string) (*string, *string) {
	v := strings.TrimSpace(input)
	if v == "" {
		return nil, nil
	}
	nonempty := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	if u, e := url.Parse(v); e == nil && u.IsAbs() {
		return nonempty(u.Query().Get("code")), nonempty(u.Query().Get("state"))
	}
	if strings.Contains(v, "#") {
		p := strings.SplitN(v, "#", 2)
		return nonempty(p[0]), nonempty(p[1])
	}
	if strings.Contains(v, "code=") {
		q, e := url.ParseQuery(v)
		if e != nil {
			return nil, nil
		}
		return nonempty(q.Get("code")), nonempty(q.Get("state"))
	}
	return nonempty(v), nil
}
