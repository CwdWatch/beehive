package types

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
)

const FramePrefixBytes = 8

type PrivateFrameLimits struct{ MaxHeaderBytes, MaxPayloadBytes int }

var DefaultPrivateFrameLimits = PrivateFrameLimits{1 << 20, 1 << 30}

type PrivateFrame struct {
	Header  json.RawMessage
	Payload []byte
}
type PrivateFrameDecoder struct {
	buffer []byte
	Limits PrivateFrameLimits
}

func NewPrivateFrameDecoder(l PrivateFrameLimits) *PrivateFrameDecoder {
	return &PrivateFrameDecoder{Limits: l}
}
func (d *PrivateFrameDecoder) BufferedBytes() int { return len(d.buffer) }
func EncodePrivateFrame(h json.RawMessage, payload []byte, l PrivateFrameLimits) ([]byte, error) {
	if len(h) == 0 {
		return nil, fmt.Errorf("Private frame header cannot be empty")
	}
	if len(h) > l.MaxHeaderBytes {
		return nil, fmt.Errorf("Invalid private frame header length: %d", len(h))
	}
	if len(payload) > l.MaxPayloadBytes {
		return nil, fmt.Errorf("Invalid private frame payload length: %d", len(payload))
	}
	var obj map[string]json.RawMessage
	if e := json.Unmarshal(h, &obj); e != nil || obj == nil {
		return nil, fmt.Errorf("Invalid private frame routing header")
	}
	b := make([]byte, 8+len(h)+len(payload))
	binary.BigEndian.PutUint32(b, uint32(len(h)))
	binary.BigEndian.PutUint32(b[4:], uint32(len(payload)))
	copy(b[8:], h)
	copy(b[8+len(h):], payload)
	return b, nil
}
func (d *PrivateFrameDecoder) Push(chunk []byte) ([]PrivateFrame, error) {
	d.buffer = append(d.buffer, chunk...)
	out := []PrivateFrame{}
	offset := 0
	for len(d.buffer)-offset >= 8 {
		h := int(binary.BigEndian.Uint32(d.buffer[offset:]))
		p := int(binary.BigEndian.Uint32(d.buffer[offset+4:]))
		if h == 0 {
			return nil, fmt.Errorf("Private frame header cannot be empty")
		}
		if h > d.Limits.MaxHeaderBytes || p > d.Limits.MaxPayloadBytes {
			return nil, fmt.Errorf("Invalid private frame length")
		}
		n := 8 + h + p
		if len(d.buffer)-offset < n {
			break
		}
		header := append(json.RawMessage(nil), d.buffer[offset+8:offset+8+h]...)
		var obj map[string]json.RawMessage
		if e := json.Unmarshal(header, &obj); e != nil || obj == nil {
			return nil, fmt.Errorf("Invalid private frame routing header")
		}
		payload := append([]byte(nil), d.buffer[offset+8+h:offset+n]...)
		out = append(out, PrivateFrame{header, payload})
		offset += n
	}
	d.buffer = append([]byte(nil), d.buffer[offset:]...)
	return out, nil
}
func WriteFrame(w io.Writer, header json.RawMessage, payload []byte, limits PrivateFrameLimits) error {
	frame, err := EncodePrivateFrame(header, payload, limits)
	if err != nil {
		return err
	}
	if err = writeFramePart(w, frame); err != nil {
		return err
	}
	if flusher, ok := w.(interface{ Flush() error }); ok {
		return flusher.Flush()
	}
	return nil
}

// WriteFrameSegments writes the header and payload separately to avoid copying
// a payload-sized buffer while preserving the private-frame wire format.
func WriteFrameSegments(w io.Writer, header json.RawMessage, payload []byte, limits PrivateFrameLimits) error {
	if len(header) == 0 {
		return fmt.Errorf("Private frame header cannot be empty")
	}
	if len(header) > limits.MaxHeaderBytes {
		return fmt.Errorf("Invalid private frame header length: %d", len(header))
	}
	if len(payload) > limits.MaxPayloadBytes {
		return fmt.Errorf("Invalid private frame payload length: %d", len(payload))
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(header, &obj); err != nil || obj == nil {
		return fmt.Errorf("Invalid private frame routing header")
	}
	prefix := make([]byte, 8)
	binary.BigEndian.PutUint32(prefix, uint32(len(header)))
	binary.BigEndian.PutUint32(prefix[4:], uint32(len(payload)))
	for _, part := range [][]byte{prefix, header, payload} {
		for len(part) > 0 {
			n, err := w.Write(part)
			if err != nil {
				return err
			}
			if n == 0 {
				return io.ErrShortWrite
			}
			part = part[n:]
		}
	}
	if flusher, ok := w.(interface{ Flush() error }); ok {
		return flusher.Flush()
	}
	return nil
}

func writeFramePart(w io.Writer, part []byte) error {
	for len(part) > 0 {
		n, err := w.Write(part)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		part = part[n:]
	}
	return nil
}

func (d *PrivateFrameDecoder) Finish() error {
	if len(d.buffer) > 0 {
		return fmt.Errorf("Private frame channel ended with %d incomplete bytes", len(d.buffer))
	}
	return nil
}

type PrivateFrameReader struct {
	Reader  io.Reader
	Decoder *PrivateFrameDecoder
	Queue   []PrivateFrame
	readErr error
}

func NewPrivateFrameReader(r io.Reader, l PrivateFrameLimits) *PrivateFrameReader {
	return &PrivateFrameReader{Reader: r, Decoder: NewPrivateFrameDecoder(l)}
}
func (r *PrivateFrameReader) BufferedBytes() int { return r.Decoder.BufferedBytes() }
func (r *PrivateFrameReader) ReadFrame() (PrivateFrame, bool, error) {
	for len(r.Queue) == 0 {
		if r.readErr != nil {
			if r.readErr == io.EOF {
				return PrivateFrame{}, false, r.Decoder.Finish()
			}
			return PrivateFrame{}, false, r.readErr
		}
		b := make([]byte, 32*1024)
		n, e := r.Reader.Read(b)
		if n > 0 {
			frames, x := r.Decoder.Push(b[:n])
			if x != nil {
				return PrivateFrame{}, false, x
			}
			r.Queue = append(r.Queue, frames...)
		}
		if e != nil {
			r.readErr = e
		}
	}
	f := r.Queue[0]
	r.Queue = r.Queue[1:]
	return f, true, nil
}
