package ai

import "encoding/binary"

type EventStreamMessage struct {
	EventType     *string
	ExceptionType *string
	Payload       []byte
}
type EventStreamDecoder struct{ buffer []byte }

func NewEventStreamDecoder() *EventStreamDecoder { return &EventStreamDecoder{} }
func crc32AWS(b []byte) uint32 {
	var table [256]uint32
	for i := range table {
		v := uint32(i)
		for j := 0; j < 8; j++ {
			if v&1 != 0 {
				v = (v >> 1) ^ 0xedb88320
			} else {
				v >>= 1
			}
		}
		table[i] = v
	}
	c := uint32(0xffffffff)
	for _, x := range b {
		c = table[byte(c)^x] ^ (c >> 8)
	}
	return ^c
}
func parseAWSHeaders(b []byte) [][2]*string {
	out := make([][2]*string, 0)
	for off := 0; off+2 <= len(b); {
		n := int(b[off])
		if off+1+n > len(b) {
			break
		}
		name := string(b[off+1 : off+1+n])
		off += 1 + n
		typ := b[off]
		off++
		var val *string
		switch typ {
		case 0, 1:
			s := "false"
			if typ == 0 {
				s = "true"
			}
			val = &s
		case 2, 3:
			off++
		case 4, 5:
			off += 2
		case 6, 7:
			if off+2 > len(b) {
				return out
			}
			l := int(binary.BigEndian.Uint16(b[off:]))
			off += 2
			if off+l > len(b) {
				return out
			}
			if typ == 7 {
				s := string(b[off : off+l])
				val = &s
			}
			off += l
		case 8:
			off += 4
		case 9:
			off += 8
		case 10, 11:
			off += 16
		default:
			return out
		}
		out = append(out, [2]*string{&name, val})
	}
	return out
}
func (d *EventStreamDecoder) Push(chunk []byte) []EventStreamMessage {
	d.buffer = append(d.buffer, chunk...)
	out := make([]EventStreamMessage, 0)
	for len(d.buffer) >= 16 {
		total := int(binary.BigEndian.Uint32(d.buffer))
		if total < 16 {
			d.buffer = nil
			break
		}
		if len(d.buffer) < total {
			break
		}
		hLen := int(binary.BigEndian.Uint32(d.buffer[4:]))
		if crc32AWS(d.buffer[:8]) != binary.BigEndian.Uint32(d.buffer[8:]) {
			d.buffer = nil
			break
		}
		msg := d.buffer[:total]
		if crc32AWS(msg[:total-4]) != binary.BigEndian.Uint32(msg[total-4:]) {
			d.buffer = d.buffer[total:]
			continue
		}
		if hLen > total-16 {
			d.buffer = d.buffer[total:]
			continue
		}
		headers := parseAWSHeaders(msg[12 : 12+hLen])
		var m EventStreamMessage
		for _, h := range headers {
			if h[1] == nil {
				continue
			}
			switch *h[0] {
			case ":event-type":
				m.EventType = h[1]
			case ":exception-type":
				m.ExceptionType = h[1]
			}
		}
		m.Payload = append([]byte(nil), msg[12+hLen:total-4]...)
		out = append(out, m)
		d.buffer = d.buffer[total:]
	}
	return out
}
