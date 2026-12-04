package core

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

func AppendTruncated(buffer *strings.Builder, truncated *bool, chars *int, text string, maxChars int) {
	if *chars >= maxChars {
		if text != "" {
			*truncated = true
		}
		return
	}
	remaining := maxChars - *chars
	n := utf8.RuneCountInString(text)
	if n <= remaining {
		buffer.WriteString(text)
		*chars += n
		return
	}
	end := runeByteOffset(text, remaining)
	buffer.WriteString(text[:end])
	*chars = maxChars
	*truncated = true
}
func runeByteOffset(text string, n int) int {
	if n <= 0 {
		return 0
	}
	i := 0
	for pos := range text {
		if i == n {
			return pos
		}
		i++
	}
	return len(text)
}

type HeadTailBuffer struct {
	head, tail                    strings.Builder
	headChars, tailChars, omitted int
}

func (b *HeadTailBuffer) IsEmpty() bool   { return b.head.Len() == 0 && b.tail.Len() == 0 }
func splitHeadTailCap(max int) (int, int) { tail := max / 4; return max - tail, tail }
func (b *HeadTailBuffer) Push(text string, max int) {
	headCap, tailCap := splitHeadTailCap(max)
	if b.headChars < headCap {
		remaining := headCap - b.headChars
		n := utf8.RuneCountInString(text)
		if n <= remaining {
			b.head.WriteString(text)
			b.headChars += n
			return
		}
		end := runeByteOffset(text, remaining)
		b.head.WriteString(text[:end])
		b.headChars = headCap
		b.pushTail(text[end:], tailCap)
		return
	}
	b.pushTail(text, tailCap)
}
func (b *HeadTailBuffer) pushTail(text string, cap int) {
	n := utf8.RuneCountInString(text)
	if n == 0 {
		return
	}
	if n >= cap {
		b.omitted += b.tailChars + n - cap
		from := runeByteOffset(text, n-cap)
		b.tail.Reset()
		b.tail.WriteString(text[from:])
		b.tailChars = cap
		return
	}
	b.tail.WriteString(text)
	b.tailChars += n
	if b.tailChars > 2*cap {
		b.dropTailFront(b.tailChars - cap)
	}
}
func (b *HeadTailBuffer) dropTailFront(chars int) {
	text := b.tail.String()
	end := runeByteOffset(text, chars)
	remaining := text[end:]
	b.tail.Reset()
	b.tail.WriteString(remaining)
	b.tailChars -= chars
	b.omitted += chars
}
func (b *HeadTailBuffer) Finish(max int) string {
	_, tailCap := splitHeadTailCap(max)
	if b.tailChars > tailCap {
		b.dropTailFront(b.tailChars - tailCap)
	}
	if b.omitted == 0 {
		return b.head.String() + b.tail.String()
	}
	return fmt.Sprintf("%s\n[... %d chars omitted ...]\n%s", b.head.String(), b.omitted, b.tail.String())
}
func DescribeFailure(result ExecuteResult) string {
	if result.Error != nil {
		if result.Error.Evalue == "" {
			return result.Error.Ename
		}
		return result.Error.Ename + ": " + result.Error.Evalue
	}
	return strings.TrimRightFunc(result.Stderr, unicode.IsSpace)
}
