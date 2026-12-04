package luastrings

import (
	"strconv"
	"strings"
)

var names = []byte("abtnvfr")

// Quote returns s encoded as a valid Lua short string literal delimited by quote.
func Quote(s string, quote byte) string {
	var builder strings.Builder
	builder.Grow(len(s) + 2)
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
	return builder.String()
}
