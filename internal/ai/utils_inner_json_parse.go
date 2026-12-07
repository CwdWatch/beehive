package ai

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf16"

	shared "github.com/csmoke66/beehive/internal/types"
)

var validJSONEscapes = map[rune]bool{'"': true, '\\': true, '/': true, 'b': true, 'f': true, 'n': true, 'r': true, 't': true}

func repairJSON(input string) string {
	chars := []rune(input)
	var out strings.Builder
	inside := false
	for i := 0; i < len(chars); i++ {
		ch := chars[i]
		if !inside {
			out.WriteRune(ch)
			if ch == '"' {
				inside = true
			}
			continue
		}
		if ch == '"' {
			out.WriteRune(ch)
			inside = false
			continue
		}
		if ch == '\\' {
			if i+1 < len(chars) {
				next := chars[i+1]
				if next == 'u' {
					end := i + 6
					if end <= len(chars) {
						valid := true
						for _, c := range chars[i+2 : end] {
							if !isHex(c) {
								valid = false
							}
						}
						if valid {
							out.WriteString("\\u")
							out.WriteString(string(chars[i+2 : end]))
							i += 5
							continue
						}
					}
					out.WriteString("\\\\")
					continue
				}
				if validJSONEscapes[next] {
					out.WriteRune('\\')
					out.WriteRune(next)
					i++
					continue
				}
			}
			out.WriteString("\\\\")
			continue
		}
		if ch <= 0x1f {
			switch ch {
			case '\b':
				out.WriteString("\\b")
			case '\f':
				out.WriteString("\\f")
			case '\n':
				out.WriteString("\\n")
			case '\r':
				out.WriteString("\\r")
			case '\t':
				out.WriteString("\\t")
			default:
				fmt.Fprintf(&out, "\\u%04x", ch)
			}
			continue
		}
		out.WriteRune(ch)
	}
	return out.String()
}
func isHex(r rune) bool { return r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F' }
func parseJSONWithRepair(input string) (any, error) {
	v, e := decodeJSON(input)
	if e == nil {
		return v, nil
	}
	repaired := repairJSON(input)
	if repaired == input {
		return nil, e
	}
	return decodeJSON(repaired)
}
func ParseJSONWithRepair(input string) (any, error) { return parseJSONWithRepair(input) }
func decodeJSON(input string) (any, error) {
	d := json.NewDecoder(strings.NewReader(input))
	d.UseNumber()
	var v any
	if e := d.Decode(&v); e != nil {
		return nil, e
	}
	var extra any
	if e := d.Decode(&extra); e == nil {
		return nil, errors.New("trailing JSON value")
	} else if e != io.EOF {
		return nil, e
	}
	return v, nil
}

type ParseError string

const (
	ParseInvalid   ParseError = "invalid JSON"
	ParseTruncated ParseError = "truncated JSON"
)

func (e ParseError) Error() string { return string(e) }

type partialParser struct {
	chars            []rune
	pos              int
	ordered          bool
	preserveUnsigned bool
}

func (p *partialParser) peek() rune {
	if p.pos >= len(p.chars) {
		return -1
	}
	return p.chars[p.pos]
}
func (p *partialParser) bump() rune {
	c := p.peek()
	if c >= 0 {
		p.pos++
	}
	return c
}
func (p *partialParser) skipWS() {
	for c := p.peek(); c == ' ' || c == '\t' || c == '\n' || c == '\r'; c = p.peek() {
		p.pos++
	}
}
func parsePartialJSON(input string) (any, error) {
	return parsePartialJSONMode(input, false)
}
func parsePartialJSONMode(input string, ordered bool) (any, error) {
	p := partialParser{chars: []rune(input), ordered: ordered}
	p.skipWS()
	v, e := p.value()
	if e != nil {
		return nil, e
	}
	p.skipWS()
	if p.pos < len(p.chars) {
		return nil, ParseInvalid
	}
	return v, nil
}
func ParsePartialJSON(input string) (any, error) { return parsePartialJSON(input) }
func (p *partialParser) value() (any, error) {
	switch c := p.peek(); {
	case c == '{':
		return p.object()
	case c == '[':
		return p.array()
	case c == '"':
		s, _, e := p.string()
		return s, e
	case c == 't':
		return p.literal("true", true)
	case c == 'f':
		return p.literal("false", false)
	case c == 'n':
		return p.literal("null", nil)
	case c == '-' || c >= '0' && c <= '9':
		return p.number()
	default:
		return nil, ParseInvalid
	}
}
func (p *partialParser) literal(text string, value any) (any, error) {
	for _, want := range text {
		got := p.bump()
		if got < 0 {
			return nil, ParseTruncated
		}
		if got != want {
			return nil, ParseInvalid
		}
	}
	return value, nil
}
func (p *partialParser) number() (any, error) {
	start := p.pos
	for c := p.peek(); c >= '0' && c <= '9' || c == '-' || c == '+' || c == '.' || c == 'e' || c == 'E'; c = p.peek() {
		p.pos++
	}
	raw := string(p.chars[start:p.pos])
	candidate := raw
	for candidate != "" {
		if validNumber(candidate) {
			break
		}
		candidate = strings.TrimRight(candidate, ".eE+-")
		if candidate != "" && validNumber(candidate) {
			break
		}
		if len(candidate) > 1 {
			candidate = candidate[:len(candidate)-1]
		} else {
			candidate = ""
		}
	}
	if candidate == "" {
		return nil, ParseInvalid
	}
	if candidate == raw {
		p.pos = start + len([]rune(candidate))
	} else {
		p.pos = start + len([]rune(raw))
	}
	if !strings.ContainsAny(candidate, ".eE") {
		if n, err := strconv.ParseInt(candidate, 10, 64); err == nil {
			return json.Number(strconv.FormatInt(n, 10)), nil
		}
		if p.preserveUnsigned {
			if n, err := strconv.ParseUint(candidate, 10, 64); err == nil {
				return json.Number(strconv.FormatUint(n, 10)), nil
			}
		}
	}
	n, err := strconv.ParseFloat(candidate, 64)
	if err != nil {
		return nil, ParseInvalid
	}
	formatted := strconv.FormatFloat(n, 'g', -1, 64)
	if !strings.ContainsAny(formatted, ".eE") {
		formatted += ".0"
	}
	return json.Number(formatted), nil
}
func validNumber(s string) bool {
	var n json.Number
	if json.Unmarshal([]byte(s), &n) != nil {
		return false
	}
	if _, e := strconv.ParseFloat(s, 64); e != nil {
		return false
	}
	return true
}
func (p *partialParser) string() (string, bool, error) {
	p.bump()
	var out strings.Builder
	for {
		c := p.bump()
		if c < 0 {
			return out.String(), false, nil
		}
		if c == '"' {
			return out.String(), true, nil
		}
		if c != '\\' {
			out.WriteRune(c)
			continue
		}
		esc := p.bump()
		if esc < 0 {
			return out.String(), false, nil
		}
		switch esc {
		case '"', '\\', '/':
			out.WriteRune(esc)
		case 'b':
			out.WriteRune('\b')
		case 'f':
			out.WriteRune('\f')
		case 'n':
			out.WriteRune('\n')
		case 'r':
			out.WriteRune('\r')
		case 't':
			out.WriteRune('\t')
		case 'u':
			var digits [4]rune
			complete := true
			for i := range digits {
				d := p.bump()
				if d < 0 {
					complete = false
					break
				}
				if !isHex(d) {
					return "", false, ParseInvalid
				}
				digits[i] = d
			}
			if !complete {
				return out.String(), false, nil
			}
			u64, _ := strconv.ParseUint(string(digits[:]), 16, 16)
			u := uint16(u64)
			if u >= 0xD800 && u < 0xDC00 {
				if p.pos+1 < len(p.chars) && p.chars[p.pos] == '\\' && p.chars[p.pos+1] == 'u' {
					save := p.pos
					p.pos += 2
					var low [4]rune
					ok := true
					for i := range low {
						d := p.bump()
						if d < 0 {
							ok = false
							break
						}
						if !isHex(d) {
							return "", false, ParseInvalid
						}
						low[i] = d
					}
					if !ok {
						p.pos = save
						return out.String(), false, nil
					}
					n, _ := strconv.ParseUint(string(low[:]), 16, 16)
					lo := uint16(n)
					if lo < 0xDC00 || lo >= 0xE000 {
						return "", false, ParseInvalid
					}
					out.WriteRune(utf16.DecodeRune(rune(u), rune(lo)))
					continue
				}
				out.WriteRune('\uFFFD')
			} else if u >= 0xDC00 && u < 0xE000 {
				out.WriteRune('\uFFFD')
			} else {
				out.WriteRune(rune(u))
			}
		default:
			return "", false, ParseInvalid
		}
	}
}
func (p *partialParser) array() (any, error) {
	p.bump()
	items := []any{}
	for {
		p.skipWS()
		switch c := p.peek(); {
		case c < 0:
			return items, nil
		case c == ']':
			p.bump()
			return items, nil
		case c == ',' && len(items) == 0:
			return nil, ParseInvalid
		case c == ',':
			p.bump()
			p.skipWS()
			if p.peek() < 0 {
				return items, nil
			}
			if p.peek() == ']' {
				p.bump()
				return items, nil
			}
		}
		v, e := p.value()
		if e == ParseTruncated {
			p.pos = len(p.chars)
			return items, nil
		}
		if e != nil {
			return nil, e
		}
		items = append(items, v)
		p.skipWS()
		switch p.peek() {
		case -1:
			return items, nil
		case ',':
			p.bump()
		case ']':
			p.bump()
			return items, nil
		default:
			return nil, ParseInvalid
		}
	}
}
func (p *partialParser) object() (any, error) {
	p.bump()
	values := map[string]any{}
	ordered := shared.NewOrderedObject()
	var obj any = values
	if p.ordered {
		obj = &ordered
	}
	for {
		p.skipWS()
		switch c := p.peek(); {
		case c < 0:
			return obj, nil
		case c == '}':
			p.bump()
			return obj, nil
		case c == ',' && len(values) > 0:
			p.bump()
			p.skipWS()
			if p.peek() < 0 {
				return obj, nil
			}
			if p.peek() == '}' {
				p.bump()
				return obj, nil
			}
		case c == '"':
		default:
			return nil, ParseInvalid
		}
		key, closed, e := p.string()
		if e != nil {
			return nil, ParseInvalid
		}
		p.skipWS()
		if !closed || p.peek() != ':' {
			p.pos = len(p.chars)
			return obj, nil
		}
		p.bump()
		p.skipWS()
		if p.peek() < 0 {
			p.pos = len(p.chars)
			return obj, nil
		}
		value, e := p.value()
		if e == ParseTruncated {
			p.pos = len(p.chars)
			return obj, nil
		}
		if e != nil {
			return nil, e
		}
		values[key] = value
		if p.ordered {
			raw, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			ordered.Set(key, raw)
		}
		p.skipWS()
		switch p.peek() {
		case -1:
			return obj, nil
		case ',':
			p.bump()
		case '}':
			p.bump()
			return obj, nil
		default:
			return nil, ParseInvalid
		}
	}
}
func parseStreamingJSON(input *string) any {
	empty := map[string]any{}
	if input == nil || strings.TrimSpace(*input) == "" {
		return empty
	}
	if v, e := parseJSONWithRepair(*input); e == nil {
		return v
	}
	if v, e := parsePartialJSON(*input); e == nil {
		return v
	}
	repaired := repairJSON(*input)
	if v, e := parsePartialJSON(repaired); e == nil {
		return v
	}
	return empty
}
func ParseStreamingJSON(input *string) any { return parseStreamingJSON(input) }

const eagerParseLength = 8 * 1024

type StreamingJSONAccumulator struct {
	text         strings.Builder
	lenUTF16     int
	parsedLength int
}

func NewStreamingJSONAccumulator(text string) *StreamingJSONAccumulator {
	a := &StreamingJSONAccumulator{lenUTF16: utf16Length(text)}
	a.text.WriteString(text)
	return a
}
func (a *StreamingJSONAccumulator) Text() string { return a.text.String() }
func (a *StreamingJSONAccumulator) Append(delta string) (any, bool) {
	a.text.WriteString(delta)
	a.lenUTF16 += utf16Length(delta)
	n := a.lenUTF16
	if n > eagerParseLength && 16*(n-a.parsedLength) < a.parsedLength {
		return nil, false
	}
	return a.parse(), true
}
func (a *StreamingJSONAccumulator) Flush() (any, bool) {
	if a.parsedLength == a.lenUTF16 {
		return nil, false
	}
	return a.parse(), true
}
func (a *StreamingJSONAccumulator) parse() any {
	a.parsedLength = a.lenUTF16
	text := a.text.String()
	return parseStreamingJSON(&text)
}
func utf16Length(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}
