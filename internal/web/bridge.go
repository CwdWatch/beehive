package web

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/csmoke66/beehive/internal/types"
)

// bridge upgrades a browser connection and forwards its text frames as daemon JSONL.
func (s *appState) bridge(w http.ResponseWriter, r *http.Request) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || !strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade") {
		http.Error(w, "websocket upgrade required", http.StatusBadRequest)
		return
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		http.Error(w, "missing websocket key", 400)
		return
	}
	h, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket unsupported", 500)
		return
	}
	client, rw, e := h.Hijack()
	if e != nil {
		return
	}
	defer client.Close()
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(sum[:]))
	if rw.Flush() != nil {
		return
	}
	daemon, e := types.ConnectTransport(context.Background(), s.options.SocketPath)
	if e != nil {
		return
	}
	defer daemon.Close()
	done := make(chan struct{})
	var writeMu sync.Mutex
	writeMessage := func(op byte, payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		if err := writeFrame(rw.Writer, op, payload); err != nil {
			return err
		}
		return rw.Flush()
	}
	go func() {
		defer close(done)
		defer client.Close()
		br := bufio.NewReader(daemon)
		for {
			line, e := br.ReadString('\n')
			line = strings.TrimRight(line, "\r\n")
			if len(line) > 0 {
				if writeMessage(1, []byte(line)) != nil {
					return
				}
			}
			if e != nil {
				return
			}
		}
	}()
	var message []byte
	for {
		op, fin, p, e := readFrame(rw.Reader)
		if e != nil {
			return
		}
		switch op {
		case 0, 1:
			// Browsers split large messages (an attached image) into continuation frames.
			if op == 1 {
				message = nil
			}
			message = append(message, p...)
			if len(message) > maxWebSocketMessage {
				return
			}
			if !fin {
				continue
			}
			var compact bytes.Buffer
			if json.Compact(&compact, message) != nil {
				return
			}
			message = nil
			compact.WriteByte('\n')
			if _, e = io.Copy(daemon, &compact); e != nil {
				return
			}
		case 8:
			_ = writeMessage(8, p)
			return
		case 9:
			if writeMessage(10, p) != nil {
				return
			}
		}
		select {
		case <-done:
			return
		default:
		}
	}
}

const maxWebSocketMessage = 100 << 20

func readFrame(r io.Reader) (byte, bool, []byte, error) {
	var h [2]byte
	if _, e := io.ReadFull(r, h[:]); e != nil {
		return 0, false, nil, e
	}
	op := h[0] & 15
	fin := h[0]&0x80 != 0
	n := uint64(h[1] & 127)
	if n == 126 {
		var b [2]byte
		if _, e := io.ReadFull(r, b[:]); e != nil {
			return 0, false, nil, e
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	} else if n == 127 {
		var b [8]byte
		if _, e := io.ReadFull(r, b[:]); e != nil {
			return 0, false, nil, e
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if n > maxWebSocketMessage {
		return 0, false, nil, fmt.Errorf("websocket frame too large")
	}
	var mask [4]byte
	if h[1]&128 != 0 {
		if _, e := io.ReadFull(r, mask[:]); e != nil {
			return 0, false, nil, e
		}
	}
	p := make([]byte, int(n))
	if _, e := io.ReadFull(r, p); e != nil {
		return 0, false, nil, e
	}
	if h[1]&128 != 0 {
		for i := range p {
			p[i] ^= mask[i%4]
		}
	}
	return op, fin, p, nil
}
func writeFrame(w io.Writer, op byte, p []byte) error {
	h := []byte{0x80 | op}
	switch {
	case len(p) < 126:
		h = append(h, byte(len(p)))
	case uint64(len(p)) <= 65535:
		h = append(h, 126, byte(len(p)>>8), byte(len(p)))
	default:
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(len(p)))
		h = append(h, 127)
		h = append(h, b[:]...)
	}
	if _, e := w.Write(h); e != nil {
		return e
	}
	_, e := w.Write(p)
	return e
}
