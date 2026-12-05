package types

import (
	"bytes"
	"io"
	"testing"
)

type shortFrameWriter struct{ bytes.Buffer }

func (w *shortFrameWriter) Write(p []byte) (int, error) {
	if len(p) > 3 {
		p = p[:3]
	}
	return w.Buffer.Write(p)
}

type eofFrameReader struct{ data []byte }

func (r *eofFrameReader) Read(p []byte) (int, error) {
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, io.EOF
}

func TestPrivateFrameShortIO(t *testing.T) {
	header := []byte(`{"sequence":18446744073709551615}`)
	var w shortFrameWriter
	if err := WriteFrame(&w, header, []byte("payload"), DefaultPrivateFrameLimits); err != nil {
		t.Fatal(err)
	}
	reader := NewPrivateFrameReader(&eofFrameReader{data: w.Bytes()}, DefaultPrivateFrameLimits)
	frame, ok, err := reader.ReadFrame()
	if err != nil || !ok || !bytes.Equal(frame.Header, header) || string(frame.Payload) != "payload" {
		t.Fatalf("frame=%+v ok=%v err=%v", frame, ok, err)
	}
	_, ok, err = reader.ReadFrame()
	if err != nil || ok {
		t.Fatalf("EOF: ok=%v err=%v", ok, err)
	}
}
