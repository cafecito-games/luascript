// Package scanner implements a tokeniser for lua.
// Inspired by https://talks.golang.org/2011/lex.slide#1
package scanner

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cafecito-games/luascript/internal/token"
)

const tokenSlabSize = 64

// Scanner holds the state of the scanner.
type Scanner struct {
	name             string // used only for error reports.
	input            []byte // the string being scanned.
	start, last, pos token.Pos
	buffer           [3]token.Token // Three buffered tokens give headroom beyond a two-token state transition.
	bufferHead       int
	bufferCount      int
	inlineTokens     [8]token.Token
	inlineUsed       int
	tokenSlab        []token.Token
	state            stateFn
	errorMsg         string
	reservedGlobal   bool // when true, "global" is a reserved keyword
}

type Option func(*Scanner)

// Specializes in scanning a number, used in file:read("n")
func ForNumber() Option {
	return func(s *Scanner) {
		s.state = scanNumberPrefix
	}
}

// WithReservedGlobal makes "global" a reserved keyword (emitted as
// KwGlobal). By default "global" is a soft keyword handled by the parser.
func WithReservedGlobal() Option {
	return func(s *Scanner) {
		s.reservedGlobal = true
	}
}

func WithStartLine(l int) Option {
	return func(s *Scanner) {
		pos := token.Pos{Line: l, Column: 1}
		s.start = pos
		s.pos = pos
	}
}

// New creates a new scanner for the input string.
func New(name string, input []byte, opts ...Option) *Scanner {
	l := &Scanner{
		name:  name,
		input: input,
		state: scanToken,
		pos:   token.Pos{Line: 1, Column: 1},
		start: token.Pos{Line: 1, Column: 1},
	}
	for _, opt := range opts {
		opt(l)
	}
	return l
}

// stateFn represents the state of the scanner
// as a function that returns the next state.
type stateFn func(*Scanner) stateFn

// emit passes an item back to the client.
func (l *Scanner) emit(tp token.Type) {
	if tp == token.INVALID {
		l.errorToken(token.INVALID, l.start, "illegal character")
		return
	}
	l.pushToken(token.Token{
		Type: tp,
		Lit:  l.lit(),
		Pos:  l.start,
	})
	l.start = l.pos
}

func (l *Scanner) pushToken(tok token.Token) {
	if l.bufferCount >= len(l.buffer) {
		panic("scanner token buffer overflow")
	}
	index := (l.bufferHead + l.bufferCount) % len(l.buffer)
	l.buffer[index] = tok
	l.bufferCount++
}

func (l *Scanner) allocateToken(tok token.Token) *token.Token {
	if l.inlineUsed < len(l.inlineTokens) {
		slot := &l.inlineTokens[l.inlineUsed]
		l.inlineUsed++
		*slot = tok
		return slot
	}
	if len(l.tokenSlab) == 0 {
		l.tokenSlab = make([]token.Token, tokenSlabSize)
	}
	slot := &l.tokenSlab[0]
	l.tokenSlab = l.tokenSlab[1:]
	*slot = tok
	return slot
}

func (l *Scanner) lit() []byte {
	return l.input[l.start.Offset:l.pos.Offset]
}

// next returns the next rune in the input.
func (l *Scanner) next() rune {
	i := l.pos.Offset
	if i >= len(l.input) {
		l.last = l.pos
		return -1
	}
	l.last = l.pos
	if b := l.input[i]; b < utf8.RuneSelf {
		l.pos.Offset = i + 1
		if b != '\n' && b != '\r' {
			l.pos.Column++
			return rune(b)
		}
		if b == '\n' {
			if i+1 < len(l.input) && l.input[i+1] == '\r' {
				l.pos.Offset++
			}
		} else if i+1 < len(l.input) && l.input[i+1] == '\n' {
			l.pos.Offset++
		}
		l.pos.Line++
		l.pos.Column = 1
		return '\n'
	}
	c, width := utf8.DecodeRune(l.input[i:])
	l.pos.Offset += width
	l.pos.Column++
	return c
}

// ignore skips over the pending input before this point.
func (l *Scanner) ignore() {
	l.start = l.pos
	l.last = token.Pos{}
}

// backup steps back one rune.
// Can be called only once per call of next.
func (l *Scanner) backup() {
	l.pos = l.last
}

// peek returns but does not consume
// the next rune in the input.
func (l *Scanner) peek() rune {
	next := l.next()
	l.backup()
	return next
}

// accept consumes the next rune
// if it's from the valid set.
func (l *Scanner) accept(valid string) bool {
	if strings.ContainsRune(valid, l.next()) {
		return true
	}
	l.backup()
	return false
}

// errorToken records an error token at pos and terminates the scan.
func (l *Scanner) errorToken(tp token.Type, pos token.Pos, msg string) stateFn {
	l.errorMsg = msg
	l.pushToken(token.Token{
		Type: tp,
		Lit:  l.lit(),
		Pos:  pos,
	})
	return nil
}

func (l *Scanner) errorMsgToken(tp token.Type, msg string) stateFn {
	return l.errorToken(tp, l.start, msg)
}

func formatStartLine(prefix string, line int) string {
	return prefix + strconv.Itoa(line) + ")"
}

// Scan returns the next item from the input (or nil)
func (l *Scanner) Scan() *token.Token {
	for {
		if l.bufferCount > 0 {
			tok := l.buffer[l.bufferHead]
			l.bufferHead = (l.bufferHead + 1) % len(l.buffer)
			l.bufferCount--
			return l.allocateToken(tok)
		}
		if l.state == nil {
			return nil
		}
		l.state = l.state(l)
	}
}

// ErrorMsg returns the current error message or an empty string if there is none.
func (l *Scanner) ErrorMsg() string {
	return l.errorMsg
}
