package web

import (
	"net/http"
	"strings"
)

const cookieName = "bh_web_token"

func constantTimeEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := range a {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

func cookieToken(header http.Header) (string, bool) {
	for _, line := range header.Values("Cookie") {
		for _, pair := range strings.Split(line, ";") {
			name, value, ok := strings.Cut(strings.TrimSpace(pair), "=")
			if ok && name == cookieName {
				return value, true
			}
		}
	}
	return "", false
}
func bearerToken(header http.Header) (string, bool) {
	value := header.Get("Authorization")
	token, ok := strings.CutPrefix(value, "Bearer ")
	return token, ok
}
func queryToken(raw string) string {
	for _, part := range strings.Split(raw, "&") {
		if token, ok := strings.CutPrefix(part, "token="); ok {
			return token
		}
	}
	return ""
}

func (s *appState) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		allowed := false
		for _, candidate := range s.options.AllowedHosts {
			if candidate == host {
				allowed = true
				break
			}
		}
		if !allowed {
			http.Error(w, "unexpected Host header", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			originHost := origin
			if _, rest, ok := strings.Cut(origin, "://"); ok {
				originHost = rest
			}
			if originHost != host {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		}
		token := s.options.Token
		if r.URL.Path == "/" && constantTimeEqual(queryToken(r.URL.RawQuery), token) {
			http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		presented, ok := cookieToken(r.Header)
		if !ok {
			presented, ok = bearerToken(r.Header)
		}
		if ok && constantTimeEqual(presented, token) {
			next.ServeHTTP(w, r)
			return
		}
		http.Error(w, "Unauthorized. Open the URL printed by `beehive web` (it carries the access token).", http.StatusUnauthorized)
	})
}
