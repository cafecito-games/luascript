// Package scanner implements a tokeniser for lua.
// Inspired by https://talks.golang.org/2011/lex.slide#1
package scanner

import (
	"fmt"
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
	buffer           [2]token.Token // Two buffered tokens are sufficient for a single state transition.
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
	lit := l.lit()
	if tp == token.INVALID {
		fmt.Println("Cannot emit", string(lit))
		panic("emit bails out")
	}
	l.pushToken(token.Token{
		Type: tp,
		Lit:  lit,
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
		// fmt.Println("NEXT EOF")
		return -1
	}
	c, width := utf8.DecodeRune(l.input[i:])
	l.last = l.pos
	l.pos.Offset += width
	i += width
	switch c {
	case '\n':
		if i < len(l.input) && l.input[i] == '\r' {
			l.pos.Offset++
		}
		l.pos.Line++
		l.pos.Column = 1
	case '\r':
		if i < len(l.input) && l.input[i] == '\n' {
			l.pos.Offset++
		}
		l.pos.Line++
		l.pos.Column = 1
		c = '\n'
	default:
		l.pos.Column++
	}
	// fmt.Println("NEXT", strconv.QuoteRune(c))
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

func (l *Scanner) acceptRune(r rune) bool {
	if l.next() == r {
		return true
	}
	l.backup()
	return false
}

// errorf returns an error token and terminates the scan
// by passing back a nil pointer that will be the next
// state, terminating l.run.
func (l *Scanner) errorf(tp token.Type, format string, args ...any) stateFn {
	l.errorMsg = fmt.Sprintf(format, args...)
	l.pushToken(token.Token{
		Type: tp,
		Lit:  l.lit(),
		Pos:  l.start,
	})
	return nil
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
