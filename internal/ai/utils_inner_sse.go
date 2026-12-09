package ai

import "strings"

type ServerSentEvent struct {
	Event *string
	Data  string
	Raw   []string
}
type sseDecoderState struct {
	event *string
	data  []string
	raw   []string
}

func (s *sseDecoderState) flush() *ServerSentEvent {
	if s.event == nil && len(s.data) == 0 {
		return nil
	}
	event := &ServerSentEvent{Event: s.event, Data: strings.Join(s.data, "\n"), Raw: s.raw}
	s.event = nil
	s.data = nil
	s.raw = nil
	return event
}
func (s *sseDecoderState) decodeLine(line string) *ServerSentEvent {
	if line == "" {
		return s.flush()
	}
	s.raw = append(s.raw, line)
	if strings.HasPrefix(line, ":") {
		return nil
	}
	name, value, hasColon := strings.Cut(line, ":")
	if hasColon {
		value = strings.TrimPrefix(value, " ")
	}
	switch name {
	case "event":
		v := value
		s.event = &v
	case "data":
		s.data = append(s.data, value)
	}
	return nil
}

type SseDecoder struct {
	state  sseDecoderState
	buffer string
}

func NewSseDecoder() *SseDecoder { return &SseDecoder{} }
func (d *SseDecoder) PushText(text string) []ServerSentEvent {
	index := len(d.buffer)
	if index > 0 && d.buffer[index-1] == '\r' {
		index--
	}
	d.buffer += text
	events := []ServerSentEvent{}
	lineStart := 0
	for index < len(d.buffer) {
		var breakLen int
		switch d.buffer[index] {
		case '\r':
			if index+1 == len(d.buffer) {
				d.buffer = d.buffer[lineStart:]
				return events
			}
			if d.buffer[index+1] == '\n' {
				breakLen = 2
			} else {
				breakLen = 1
			}
		case '\n':
			breakLen = 1
		default:
			index++
			continue
		}
		if event := d.state.decodeLine(d.buffer[lineStart:index]); event != nil {
			events = append(events, *event)
		}
		index += breakLen
		lineStart = index
	}
	d.buffer = d.buffer[lineStart:]
	return events
}
func (d *SseDecoder) Finish() []ServerSentEvent {
	events := []ServerSentEvent{}
	if d.buffer != "" {
		line := strings.TrimSuffix(d.buffer, "\r")
		d.buffer = ""
		if event := d.state.decodeLine(line); event != nil {
			events = append(events, *event)
		}
	}
	if event := d.state.flush(); event != nil {
		events = append(events, *event)
	}
	return events
}
