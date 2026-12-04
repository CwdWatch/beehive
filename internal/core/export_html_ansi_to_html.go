package core

import (
	"fmt"
	"html"
	"strconv"
	"strings"
)

var ansiColors = [...]string{"#000000", "#800000", "#008000", "#808000", "#000080", "#800080", "#008080", "#c0c0c0", "#808080", "#ff0000", "#00ff00", "#ffff00", "#0000ff", "#ff00ff", "#00ffff", "#ffffff"}

type ansiTextStyle struct {
	fg, bg                       string
	bold, dim, italic, underline bool
}

func (s *ansiTextStyle) reset()     { *s = ansiTextStyle{} }
func (s ansiTextStyle) plain() bool { return s == ansiTextStyle{} }
func (s ansiTextStyle) css() string {
	p := []string{}
	if s.fg != "" {
		p = append(p, "color:"+s.fg)
	}
	if s.bg != "" {
		p = append(p, "background-color:"+s.bg)
	}
	if s.bold {
		p = append(p, "font-weight:bold")
	}
	if s.dim {
		p = append(p, "opacity:0.6")
	}
	if s.italic {
		p = append(p, "font-style:italic")
	}
	if s.underline {
		p = append(p, "text-decoration:underline")
	}
	return strings.Join(p, ";")
}
func color256ToHex(i uint64) string {
	if i < 16 {
		return ansiColors[i]
	}
	if i < 232 {
		c := i - 16
		part := func(n uint64) uint64 {
			if n == 0 {
				return 0
			}
			return 55 + n*40
		}
		return fmt.Sprintf("#%02x%02x%02x", part(c/36), part(c%36/6), part(c%6))
	}
	g := 8 + (i-232)*10
	return fmt.Sprintf("#%02x%02x%02x", g, g, g)
}
func applyANSI(params []uint64, s *ansiTextStyle) {
	for i := 0; i < len(params); i++ {
		c := params[i]
		switch {
		case c == 0:
			s.reset()
		case c == 1:
			s.bold = true
		case c == 2:
			s.dim = true
		case c == 3:
			s.italic = true
		case c == 4:
			s.underline = true
		case c == 22:
			s.bold = false
			s.dim = false
		case c == 23:
			s.italic = false
		case c == 24:
			s.underline = false
		case c >= 30 && c <= 37:
			s.fg = ansiColors[c-30]
		case c == 38:
			if i+2 < len(params) && params[i+1] == 5 {
				s.fg = color256ToHex(params[i+2])
				i += 2
			} else if i+4 < len(params) && params[i+1] == 2 {
				s.fg = fmt.Sprintf("rgb(%d,%d,%d)", params[i+2], params[i+3], params[i+4])
				i += 4
			}
		case c == 39:
			s.fg = ""
		case c >= 40 && c <= 47:
			s.bg = ansiColors[c-40]
		case c == 48:
			if i+2 < len(params) && params[i+1] == 5 {
				s.bg = color256ToHex(params[i+2])
				i += 2
			} else if i+4 < len(params) && params[i+1] == 2 {
				s.bg = fmt.Sprintf("rgb(%d,%d,%d)", params[i+2], params[i+3], params[i+4])
				i += 4
			}
		case c == 49:
			s.bg = ""
		case c >= 90 && c <= 97:
			s.fg = ansiColors[c-82]
		case c >= 100 && c <= 107:
			s.bg = ansiColors[c-92]
		}
	}
}
func ansiToHTML(text string) string {
	s := ansiTextStyle{}
	var out strings.Builder
	span := false
	rest := text
	for {
		start := strings.IndexByte(rest, 27)
		if start < 0 {
			out.WriteString(html.EscapeString(rest))
			break
		}
		after := rest[start+1:]
		if !strings.HasPrefix(after, "[") {
			out.WriteString(html.EscapeString(rest[:start+1]))
			rest = after
			continue
		}
		j := 0
		for j < len(after)-1 && ((after[j+1] >= '0' && after[j+1] <= '9') || after[j+1] == ';') {
			j++
		} // j indexes parameter bytes after '['
		if j+1 >= len(after) || after[j+1] != 'm' {
			out.WriteString(html.EscapeString(rest[:start+1]))
			rest = after
			continue
		}
		ps := after[1 : j+1]
		out.WriteString(html.EscapeString(rest[:start]))
		if span {
			out.WriteString("</span>")
			span = false
		}
		vals := []uint64{0}
		if ps != "" {
			vals = nil
			for _, p := range strings.Split(ps, ";") {
				v, e := strconv.ParseUint(p, 10, 64)
				if e != nil {
					v = 0
				}
				vals = append(vals, v)
			}
		}
		applyANSI(vals, &s)
		if !s.plain() {
			fmt.Fprintf(&out, `<span style="%s">`, s.css())
			span = true
		}
		rest = after[j+2:]
	}
	if span {
		out.WriteString("</span>")
	}
	return out.String()
}

// AnsiToHtml converts SGR terminal text to inline-styled, escaped HTML.
func AnsiToHtml(text string) string { return ansiToHTML(text) }

// AnsiLinesToHtml renders each line in an ansi-line div.
func AnsiLinesToHtml(lines []string) string {
	out := make([]string, len(lines))
	for i, line := range lines {
		v := ansiToHTML(line)
		if v == "" {
			v = "&nbsp;"
		}
		out[i] = `<div class="ansi-line">` + v + `</div>`
	}
	return strings.Join(out, "")
}
