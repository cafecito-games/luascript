package luastrings

import (
	"strconv"
	"strings"
)

var names = []byte("abtnvfr")

// QuotedLen returns the exact byte length of Quote(s, quote) without allocating.
func QuotedLen(s string, quote byte) int {
	length := 2
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == quote || c == '\\':
			length += 2
		case c >= 0x20 && c <= 0x7e:
			length++
		case c >= 7 && c <= 13:
			length += 2
		default:
			if i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9' {
				length += 4
			} else if c >= 100 {
				length += 4
			} else if c >= 10 {
				length += 3
			} else {
				length += 2
			}
		}
	}
	return length
}

// WriteQuoted writes s encoded as a valid Lua short string literal delimited by
// quote directly into builder.
func WriteQuoted(builder *strings.Builder, s string, quote byte) {
	builder.WriteByte(quote)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == quote || c == '\\':
			builder.WriteByte('\\')
			builder.WriteByte(c)
		case c >= 0x20 && c <= 0x7e:
			builder.WriteByte(c)
		case c >= 7 && c <= 13:
			builder.WriteByte('\\')
			builder.WriteByte(names[c-7])
		default:
			builder.WriteByte('\\')
			if i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9' {
				builder.WriteByte('0' + c/100)
				builder.WriteByte('0' + (c/10)%10)
				builder.WriteByte('0' + c%10)
			} else {
				builder.WriteString(strconv.FormatInt(int64(c), 10))
			}
		}
	}
	builder.WriteByte(quote)
}

// Quote returns s encoded as a valid Lua short string literal delimited by quote.
func Quote(s string, quote byte) string {
	var builder strings.Builder
	builder.Grow(QuotedLen(s, quote))
	WriteQuoted(&builder, s, quote)
	return builder.String()
}
