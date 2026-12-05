package luastrings

import "bytes"

func NormalizeNewLines(b []byte) []byte {
	if bytes.IndexByte(b, '\r') == -1 {
		return b
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		switch b[i] {
		case '\r':
			if i+1 < len(b) && b[i+1] == '\n' {
				i++
			}
			out = append(out, '\n')
		case '\n':
			if i+1 < len(b) && b[i+1] == '\r' {
				i++
			}
			out = append(out, '\n')
		default:
			out = append(out, b[i])
		}
	}
	return out
}
