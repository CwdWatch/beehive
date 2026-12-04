package ai

import (
	"bufio"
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
		key := percentDecode(strings.ReplaceAll(kv[0], "+", " "))
		if key == name {
			value := ""
			if len(kv) > 1 {
				value = percentDecode(strings.ReplaceAll(kv[1], "+", " "))
			}
			return &value
		}
	}
	return nil
}
func percentDecode(value string) string {
	src := []byte(value)
	out := make([]byte, 0, len(src))
	for i := 0; i < len(src); {
		if src[i] == '%' && i+2 < len(src) {
			if hi, ok := fromHex(src[i+1]); ok {
				if lo, ok := fromHex(src[i+2]); ok {
					out = append(out, hi<<4|lo)
					i += 3
					continue
				}
			}
		}
		out = append(out, src[i])
		i++
	}
	return strings.ToValidUTF8(string(out), "�")
}
func fromHex(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}
func escapeHTML(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&#39;").Replace(s)
}
func RenderOAuthPage(title, message string, details *string) string {
	d := ""
	if details != nil {
		d = `    <div class="details">` + escapeHTML(*details) + `</div>` + "\n"
	}
	return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>` + escapeHTML(title) + `</title>
  <style>
    body { margin: 0; min-height: 100vh; display: flex; align-items: center;
           justify-content: center; padding: 24px; background: #000; color: #fff;
           font-family: ui-sans-serif, system-ui, sans-serif; text-align: center; }
    main { width: 100%; max-width: 560px; }
    h1 { margin: 0 0 10px; font-size: 28px; line-height: 1.15; font-weight: 650; }
    p { margin: 0; line-height: 1.7; color: #a1a1aa; font-size: 15px; }
    .details { margin-top: 16px; font-family: ui-monospace, monospace; font-size: 13px;
                color: #a1a1aa; white-space: pre-wrap; word-break: break-word; }
  </style>
</head>
<body>
  <main>
    <h1>Authentication</h1>
    <p>` + escapeHTML(message) + `</p>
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
