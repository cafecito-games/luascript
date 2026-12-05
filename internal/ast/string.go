package ast

import (
	"bytes"
	"fmt"

	"github.com/cafecito-games/luascript/internal/luastrings"
	"github.com/cafecito-games/luascript/internal/token"
)

// String is a string literal.
type String struct {
	Location
	Val []byte
}

var _ ExpNode = String{}

// NewString returns a String from a token containing a Lua short string
// literal, or an error if an escape sequence is out of range.
func NewString(id *token.Token) (String, error) {
	s := luastrings.NormalizeNewLines(id.Lit)
	inner := s[1 : len(s)-1]
	if bytes.IndexByte(inner, '\\') == -1 {
		return String{
			Location: LocFromToken(id),
			Val:      inner,
		}, nil
	}
	unescaped, err := unescapeShortString(inner)
	if err != nil {
		return String{}, err
	}
	return String{
		Location: LocFromToken(id),
		Val:      unescaped,
	}, nil
}

// NewLongString returns a String computed from a token containing a Lua long
// string.
func NewLongString(id *token.Token) String {
	s := luastrings.NormalizeNewLines(id.Lit)
	idx := bytes.IndexByte(s[1:], '[') + 2
	contents := s[idx : len(s)-idx]
	if len(contents) > 0 && contents[0] == '\n' {
		contents = contents[1:]
	}
	return String{
		Location: LocFromToken(id),
		Val:      contents,
	}
}

// ProcessExp uses the given ExpProcessor to process the receiver.
func (s String) ProcessExp(p ExpProcessor) {
	p.ProcessStringExp(s)
}

// HWrite prints a tree representation of the node.
func (s String) HWrite(w HWriter) {
	w.Writef("%q", s.Val)
}

func unescapeShortString(inner []byte) ([]byte, error) {
	out := make([]byte, 0, len(inner))
	for index := 0; index < len(inner); index++ {
		if inner[index] != '\\' {
			out = append(out, inner[index])
			continue
		}
		if index+1 >= len(inner) {
			out = append(out, '\\')
			break
		}
		escapeStart := index
		index++
		switch inner[index] {
		case 'a':
			out = append(out, '\a')
		case 'b':
			out = append(out, '\b')
		case 't':
			out = append(out, '\t')
		case 'n':
			out = append(out, '\n')
		case 'v':
			out = append(out, '\v')
		case 'f':
			out = append(out, '\f')
		case 'r':
			out = append(out, '\r')
		case 'z':
			for index+1 < len(inner) && isEscapeSpace(inner[index+1]) {
				index++
			}
		case 'x', 'X':
			if index+2 < len(inner) {
				high, okHigh := hexDigitValue(inner[index+1])
				low, okLow := hexDigitValue(inner[index+2])
				if okHigh && okLow {
					out = append(out, (high<<4)|low)
					index += 2
					continue
				}
			}
			out = append(out, inner[index])
		case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
			value := int(inner[index] - '0')
			end := index + 1
			for count := 1; count < 3 && end < len(inner) && inner[end] >= '0' && inner[end] <= '9'; count++ {
				value = value*10 + int(inner[end]-'0')
				end++
			}
			if value >= 256 {
				return nil, fmt.Errorf("decimal escape sequence out of range near '%s'", inner[escapeStart:end])
			}
			out = append(out, byte(value))
			index = end - 1
		case 'u', 'U':
			if index+1 < len(inner) && inner[index+1] == '{' {
				cursor := index + 2
				var value uint64
				overflow := false
				digits := 0
				for cursor < len(inner) {
					digit, ok := hexDigitValue(inner[cursor])
					if !ok {
						break
					}
					digits++
					if !overflow {
						value = (value << 4) | uint64(digit)
						if value > 0x7fffffff {
							overflow = true
						}
					}
					cursor++
				}
				if digits > 0 && cursor < len(inner) && inner[cursor] == '}' {
					if overflow {
						return nil, fmt.Errorf("unicode escape sequence out of range near '%s'", inner[escapeStart:cursor+1])
					}
					var encoded [6]byte
					written := luastrings.UTF8EncodeInt32(encoded[:], int32(value))
					out = append(out, encoded[:written]...)
					index = cursor
					continue
				}
			}
			out = append(out, inner[index])
		default:
			out = append(out, inner[index])
		}
	}
	return out, nil
}

func isEscapeSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f'
}

func hexDigitValue(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}
