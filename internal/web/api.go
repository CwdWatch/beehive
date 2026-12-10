package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"unicode/utf8"

	"github.com/csmoke66/beehive"
	_ "github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/db"
	"github.com/csmoke66/beehive/internal/types"
)

func (s *appState) info(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	info := struct {
		Version    string `json:"version"`
		Cwd        string `json:"cwd"`
		AgentDir   string `json:"agentDir"`
		SocketPath string `json:"socketPath"`
		ExportDir  string `json:"exportDir"`
		UploadDir  string `json:"uploadDir"`
	}{s.options.Version, s.options.Cwd, s.options.AgentDir, s.options.SocketPath, filepath.Join(s.scratch, "exports"), filepath.Join(s.scratch, "uploads")}
	writeSerdeJSON(w, info)
}

func writeSerdeJSON(w http.ResponseWriter, value any) {
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(types.LiteralSerdeJSONEscapes(bytes.TrimSuffix(body.Bytes(), []byte("\n"))))
}
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func readObject(path string) (types.OrderedObject, error) {
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return types.NewOrderedObject(), nil
	}
	if e != nil {
		return types.OrderedObject{}, e
	}
	if !utf8.Valid(b) {
		return types.OrderedObject{}, errors.New("stream did not contain valid UTF-8")
	}
	if strings.TrimSpace(string(b)) == "" {
		return types.NewOrderedObject(), nil
	}
	var value json.RawMessage
	if e = json.Unmarshal(b, &value); e != nil {
		return types.OrderedObject{}, e
	}
	if value[0] != '{' {
		return types.OrderedObject{}, fmt.Errorf("%s is not a JSON object", path)
	}
	if e = types.ValidateSerdeJSONNumbers(value); e != nil {
		return types.OrderedObject{}, e
	}
	var m types.OrderedObject
	e = json.Unmarshal(value, &m)
	return m, e
}
func (s *appState) settings(w http.ResponseWriter, r *http.Request) {
	p := filepath.Join(s.options.AgentDir, "settings.json")
	if r.Method == http.MethodGet {
		m, e := readObject(p)
		if e != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, e.Error())
			return
		}
		if e = normalizeSettings(&m); e != nil {
			http.Error(w, e.Error(), http.StatusInternalServerError)
			return
		}
		b, e := json.Marshal(m)
		if e != nil {
			http.Error(w, e.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(settingsLiteralJSON(b))
		return
	}
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", 405)
		return
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(contentType, "application/") ||
		(contentType != "application/json" && !strings.HasSuffix(contentType, "+json")) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusUnsupportedMediaType)
		_, _ = io.WriteString(w, "Expected request with `Content-Type: application/json`")
		return
	}
	var rawPatch json.RawMessage
	var patch types.OrderedObject
	if json.NewDecoder(r.Body).Decode(&rawPatch) != nil ||
		types.ValidateSerdeJSONNumbers(rawPatch) != nil || json.Unmarshal(rawPatch, &patch) != nil {
		http.Error(w, "invalid JSON", 400)
		return
	}
	s.fileWrites.Lock()
	defer s.fileWrites.Unlock()
	m, e := readObject(p)
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	if e = normalizeSettings(&m); e != nil {
		http.Error(w, e.Error(), http.StatusInternalServerError)
		return
	}
	if e = normalizeSettings(&patch); e != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	for _, k := range patch.Keys {
		v := patch.Values[k]
		if string(v) == "null" {
			if _, ok := m.Values[k]; ok {
				delete(m.Values, k)
				for i, key := range m.Keys {
					if key == k {
						m.Keys[i] = m.Keys[len(m.Keys)-1]
						m.Keys = m.Keys[:len(m.Keys)-1]
						break
					}
				}
			}
		} else {
			m.Set(k, v)
		}
	}
	b, e := json.MarshalIndent(m, "", "  ")
	if e == nil {
		tmp := p + ".web-tmp"
		e = os.WriteFile(tmp, settingsLiteralJSON(b), 0600)
		if e == nil {
			e = os.Rename(tmp, p)
		}
	}
	if e != nil {
		writeIOError(w, e, http.StatusInternalServerError)
		return
	}
	b, e = json.Marshal(m)
	if e != nil {
		http.Error(w, e.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(settingsLiteralJSON(b))
}

func normalizeSettings(m *types.OrderedObject) error {
	for _, key := range m.Keys {
		value := m.Values[key]
		normalized, err := types.NormalizeSerdeJSONValue(value)
		if err != nil {
			return err
		}
		m.Values[key] = normalized
	}
	return nil
}

// Go's JSON encoder escapes HTML and the Unicode line separators; serde_json does not.
func settingsLiteralJSON(b []byte) []byte {
	var out bytes.Buffer
	for i := 0; i < len(b); i++ {
		if b[i] == '\\' && i+1 < len(b) {
			if i+6 <= len(b) {
				switch string(b[i : i+6]) {
				case `\u003c`:
					out.WriteByte('<')
				case `\u003e`:
					out.WriteByte('>')
				case `\u0026`:
					out.WriteByte('&')
				case `\u2028`:
					out.WriteString("\u2028")
				case `\u2029`:
					out.WriteString("\u2029")
				default:
					out.Write(b[i : i+2])
					i++
					continue
				}
				i += 5
				continue
			}
			out.Write(b[i : i+2])
			i++
			continue
		}
		out.WriteByte(b[i])
	}
	return out.Bytes()
}
func (s *appState) keybindings(w http.ResponseWriter, r *http.Request) {
	m, e := readObject(filepath.Join(s.options.AgentDir, "keybindings.json"))
	if e != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, e.Error())
		return
	}
	if e = normalizeSettings(&m); e != nil {
		http.Error(w, e.Error(), http.StatusInternalServerError)
		return
	}
	b, e := json.Marshal(m)
	if e != nil {
		http.Error(w, e.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(settingsLiteralJSON(b))
}
func (s *appState) groups(w http.ResponseWriter, r *http.Request) {
	d, err := db.OpenHome(s.options.AgentDir)
	if err != nil {
		writeIOError(w, err, http.StatusInternalServerError)
		return
	}
	if r.Method == http.MethodPut {
		var q struct {
			SessionID string  `json:"sessionId"`
			Label     *string `json:"label"`
		}
		if json.NewDecoder(r.Body).Decode(&q) != nil || !validID(q.SessionID) || q.Label == nil {
			http.Error(w, "invalid session id", 400)
			return
		}
		label := strings.TrimSpace(*q.Label)
		if label == "" {
			_, err = d.Exec(`DELETE FROM agent_view_groups WHERE session_id=?`, q.SessionID)
		} else {
			_, err = d.Exec(`INSERT INTO agent_view_groups(session_id,label) VALUES(?,?) ON CONFLICT(session_id) DO UPDATE SET label=excluded.label`, q.SessionID, label)
		}
		if err != nil {
			writeIOError(w, err, http.StatusInternalServerError)
			return
		}
	} else if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rows, err := d.Query(`SELECT session_id,label FROM agent_view_groups`)
	if err != nil {
		writeIOError(w, err, http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var id, label string
		if err = rows.Scan(&id, &label); err != nil {
			writeIOError(w, err, http.StatusInternalServerError)
			return
		}
		if !utf8.ValidString(label) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, "stream did not contain valid UTF-8")
			return
		}
		if validID(id) && label != "" {
			m[id] = label
		}
	}
	if err = rows.Err(); err != nil {
		writeIOError(w, err, http.StatusInternalServerError)
		return
	}
	writeSerdeJSON(w, m)
}
func validID(id string) bool {
	if id == "" {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

var uploadSeq atomic.Uint64

func writeFileError(w http.ResponseWriter, err error) {
	writeIOError(w, err, http.StatusNotFound)
}

func writeIOError(w http.ResponseWriter, err error, status int) {
	var errno syscall.Errno
	message := err.Error()
	if errors.As(err, &errno) {
		message = errno.Error()
		message = strings.ToUpper(message[:1]) + message[1:]
		message = fmt.Sprintf("%s (os error %d)", message, errno)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, message)
}

// queryPairs decodes form data like Axum's query extractor, including malformed
// percent escapes and invalid UTF-8, which are decoded lossily.
func queryPairs(raw string) [][2]string {
	decode := func(s string) string {
		var escaped strings.Builder
		for i := 0; i < len(s); i++ {
			if s[i] == '%' && (i+2 >= len(s) || !isHex(s[i+1]) || !isHex(s[i+2])) {
				escaped.WriteString("%25")
			} else {
				escaped.WriteByte(s[i])
			}
		}
		v, _ := url.QueryUnescape(escaped.String())
		return string([]rune(v))
	}
	var pairs [][2]string
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			continue
		}
		key, value, _ := strings.Cut(part, "=")
		pairs = append(pairs, [2]string{decode(key), decode(value)})
	}
	return pairs
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func (s *appState) files(w http.ResponseWriter, r *http.Request) {
	params := url.Values{}
	for _, pair := range queryPairs(r.URL.RawQuery) {
		key := pair[0]
		if key != "cwd" && key != "prefix" && key != "search" {
			continue
		}
		if _, ok := params[key]; ok {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, "Failed to deserialize query string: duplicate field `%s`", key)
			return
		}
		params[key] = []string{pair[1]}
	}
	base := s.options.Cwd
	if values, ok := params["cwd"]; ok {
		base = values[0]
	}
	if query := params.Get("search"); query != "" {
		entries := searchMatches(base, query)
		if len(entries) > 200 {
			entries = entries[:200]
		}
		out := make([]map[string]any, 0, len(entries))
		for _, item := range entries {
			out = append(out, map[string]any{"value": item.path, "path": filepath.Join(base, filepath.FromSlash(item.path)), "isDir": item.dir})
		}
		writeJSON(w, map[string]any{"dir": base, "entries": out})
		return
	}
	prefix := params.Get("prefix")
	dirpart, name := filepath.Split(prefix)
	dir := base
	if filepath.IsAbs(prefix) {
		dir = dirpart
	} else if strings.HasPrefix(prefix, "~/") {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, strings.TrimPrefix(dirpart, "~/"))
	} else if base == "" && dirpart == "" {
		dir = ""
	} else {
		dir = filepath.Join(base, dirpart)
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		writeFileError(w, e)
		return
	}
	directories, files := []map[string]any{}, []map[string]any{}
	for _, x := range entries {
		n := x.Name()
		if !strings.HasPrefix(n, name) || (!strings.HasPrefix(name, ".") && strings.HasPrefix(n, ".")) {
			continue
		}
		path := filepath.Join(dir, n)
		isDir := x.IsDir()
		if x.Type()&os.ModeSymlink != 0 {
			info, err := os.Stat(path)
			isDir = err == nil && info.IsDir()
		}
		v := prefix[:len(prefix)-len(name)] + n
		if isDir {
			directories = append(directories, map[string]any{"name": n, "value": v + "/", "path": path, "isDir": true})
			if len(directories) == 200 {
				break
			}
		} else if len(files) < 200 {
			files = append(files, map[string]any{"name": n, "value": v, "path": path, "isDir": false})
		}
	}
	out := append(directories, files[:min(len(files), 200-len(directories))]...)
	writeJSON(w, map[string]any{"dir": dir, "entries": out})
}
func (s *appState) upload(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if !plainName(name) {
		http.Error(w, "invalid file name", 400)
		return
	}
	dir := filepath.Join(s.scratch, "uploads")
	if e := os.MkdirAll(dir, 0700); e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	path := filepath.Join(dir, fmt.Sprintf("%d-%s", uploadSeq.Add(1)-1, name))
	n, e := func() (int64, error) {
		f, e := os.Create(path)
		if e != nil {
			return 0, e
		}
		defer f.Close()
		return io.Copy(f, io.LimitReader(r.Body, (100<<20)+1))
	}()
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	if n > 100<<20 {
		_ = os.Remove(path)
		http.Error(w, "upload too large", http.StatusRequestEntityTooLarge)
		return
	}
	writeJSON(w, map[string]any{"path": path, "size": n})
}
func plainName(n string) bool {
	return n != "" && n != "." && n != ".." && !strings.ContainsAny(n, "/\\\x00")
}
func (s *appState) download(w http.ResponseWriter, r *http.Request) {
	n := strings.TrimPrefix(r.URL.Path, "/api/download/")
	if !plainName(n) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "invalid file name")
		return
	}
	path := filepath.Join(s.scratch, "exports", n)
	data, err := os.ReadFile(path)
	if err != nil {
		writeFileError(w, err)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ReplaceAll(n, `"`, "")+`"`)
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(data)
}
func (s *appState) changelog(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]string{"markdown": beehive.Changelog})
}
func (s *appState) logs(w http.ResponseWriter, r *http.Request) {
	dir := filepath.Join(s.options.AgentDir, "logs")
	if strings.HasPrefix(r.URL.Path, "/api/logs/") {
		n := strings.TrimPrefix(r.URL.Path, "/api/logs/")
		if !plainName(n) {
			http.Error(w, "invalid file name", 400)
			return
		}
		tail := uint64(200)
		seenTail := false
		for _, pair := range queryPairs(r.URL.RawQuery) {
			if pair[0] != "tail" {
				continue
			}
			message := ""
			if seenTail {
				message = "duplicate field `tail`"
			} else {
				seenTail = true
				raw := pair[1]
				digits := strings.TrimPrefix(raw, "+")
				var err error
				tail, err = strconv.ParseUint(digits, 10, 64)
				if err != nil {
					reason := "invalid digit found in string"
					if raw == "" {
						reason = "cannot parse integer from empty string"
					} else if errors.Is(err, strconv.ErrRange) {
						reason = "number too large to fit in target type"
					}
					message = "tail: " + reason
				}
			}
			if message != "" {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprint(w, "Failed to deserialize query string: ", message)
				return
			}
		}
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			writeFileError(w, err)
			return
		}
		if !utf8.Valid(b) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "stream did not contain valid UTF-8")
			return
		}
		text := string(b)
		lines := strings.Split(text, "\n")
		// A trailing LF terminates the preceding line. It doesn't add another line.
		if text == "" || strings.HasSuffix(text, "\n") {
			lines = lines[:len(lines)-1]
		}
		if tail < uint64(len(lines)) {
			lines = lines[len(lines)-int(tail):]
		}
		for i := range lines {
			if i < len(lines)-1 || strings.HasSuffix(text, "\n") {
				lines[i] = strings.TrimSuffix(lines[i], "\r")
			}
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, strings.Join(lines, "\n"))
		return
	}
	var ents []os.DirEntry
	if f, err := os.Open(dir); err == nil {
		ents, _ = f.ReadDir(-1)
		_ = f.Close()
	}
	files := []map[string]any{}
	for _, x := range ents {
		if i, e := x.Info(); e == nil && i.Mode().IsRegular() {
			files = append(files, map[string]any{"name": x.Name(), "size": i.Size()})
		}
	}
	writeJSON(w, map[string]any{"dir": dir, "files": files})
}

type fileMatch struct {
	rank int
	dir  bool
	path string
}

func searchMatches(root, query string) []fileMatch {
	query = strings.ToLower(query)
	showHidden := strings.HasPrefix(query, ".")
	type pending struct {
		dir, rel string
		depth    int
	}
	queue := []pending{{root, "", 0}}
	matches := []fileMatch{}
	visited := 0
	for len(queue) > 0 && visited < 20000 {
		cur := queue[0]
		queue = queue[1:]
		entries, e := os.ReadDir(cur.dir)
		if e != nil {
			continue
		}
		for _, entry := range entries {
			visited++
			if visited > 20000 {
				break
			}
			name := entry.Name()
			isDir := entry.IsDir()
			if entry.Type()&os.ModeSymlink != 0 {
				info, err := os.Stat(filepath.Join(cur.dir, name))
				isDir = err == nil && info.IsDir()
			}
			if !showHidden && strings.HasPrefix(name, ".") {
				continue
			}
			if isDir && (name == ".git" || name == ".hg" || name == "node_modules" || name == "target") {
				continue
			}
			rel := cur.rel + name
			if isDir {
				rel += "/"
			}
			lower := strings.ToLower(rel)
			base := strings.TrimSuffix(rel, "/")
			idx := strings.LastIndex(base, "/")
			short := strings.ToLower(base[idx+1:])
			rank := -1
			if strings.HasPrefix(short, query) {
				rank = 0
			} else if strings.Contains(short, query) {
				rank = 1
			} else if strings.Contains(lower, query) {
				rank = 2
			} else {
				wanted := []rune(query)
				pos := 0
				for _, r := range lower {
					if pos < len(wanted) && r == wanted[pos] {
						pos++
					}
				}
				if pos == len(wanted) {
					rank = 3
				}
			}
			if rank >= 0 {
				matches = append(matches, fileMatch{rank, isDir, rel})
			}
			if isDir && cur.depth < 8 {
				queue = append(queue, pending{filepath.Join(cur.dir, name), rel, cur.depth + 1})
			}
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		a, b := matches[i], matches[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if len(a.path) != len(b.path) {
			return len(a.path) < len(b.path)
		}
		return a.path < b.path
	})
	return matches
}
