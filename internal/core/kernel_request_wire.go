package core

import (
	"bytes"
	"encoding/json"
)

// kernelRequestFrame retains the Rust request field order and serde_json string encoding.
func kernelRequestFrame(request Request, id, toolCallID string) (json.RawMessage, error) {
	frame, err := request.ToJSON()
	if err != nil {
		return nil, err
	}
	encodedID, err := json.Marshal(id)
	if err != nil {
		return nil, err
	}
	frame = append(frame[:len(frame)-1], []byte(`,"id":`)...)
	frame = append(frame, encodedID...)
	if toolCallID != "" {
		encodedCallID, err := json.Marshal(toolCallID)
		if err != nil {
			return nil, err
		}
		frame = append(frame, []byte(`,"toolCallId":`)...)
		frame = append(frame, encodedCallID...)
	}
	frame = append(frame, '}')
	return kernelSerdeJSONEscapes(frame), nil
}

// kernelSerdeJSONEscapes converts encoding/json escapes to serde_json's wire form.
func kernelSerdeJSONEscapes(frame []byte) []byte {
	var out bytes.Buffer
	for i := 0; i < len(frame); i++ {
		if frame[i] == '\\' && i+1 < len(frame) {
			if frame[i+1] == '\\' {
				out.Write(frame[i : i+2])
				i++
				continue
			}
			if i+6 <= len(frame) {
				var literal string
				switch string(frame[i : i+6]) {
				case `\u003c`:
					literal = "<"
				case `\u003e`:
					literal = ">"
				case `\u0026`:
					literal = "&"
				case `\u2028`:
					literal = "\u2028"
				case `\u2029`:
					literal = "\u2029"
				}
				if literal != "" {
					out.WriteString(literal)
					i += 5
					continue
				}
			}
		}
		out.WriteByte(frame[i])
	}
	return out.Bytes()
}
