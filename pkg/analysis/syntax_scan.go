package analysis

import (
	"strings"
	"unicode/utf8"

	"github.com/cafecito-games/luascript/internal/ast"
	"github.com/cafecito-games/luascript/internal/scanner"
	"github.com/cafecito-games/luascript/internal/token"
)

// lexicalToken is a snapshot token with the compiler's own classification,
// which the tolerant parser dispatches on.
type lexicalToken struct {
	span         Span
	kind         TokenKind
	lexical      token.Type
	malformed    bool
	unterminated bool
	// decoded holds the compiler's value for a complete string token.
	decoded *string
}

type scannedSyntax struct {
	// tokens ends with a zero-width token.EOF sentinel at the end of source.
	tokens     []lexicalToken
	comments   []Comment
	recoveries []Recovery
}

// scanSyntaxTokens tokenizes source with the compiler's scanner, so the two
// agree on every token boundary. The scanner stops at the first lexical
// error and drops comments; this restarts it after each error and recovers
// the comments from the gaps between tokens.
func scanSyntaxTokens(source string, reservedGlobal bool) scannedSyntax {
	state := &syntaxScan{source: source, input: []byte(source)}
	if reservedGlobal {
		state.options = []scanner.Option{scanner.WithReservedGlobal()}
	}
	for !state.done {
		state.scanFrom(state.cursor)
	}
	state.tokens = append(state.tokens, lexicalToken{
		span:    Span{Start: len(source), End: len(source)},
		lexical: token.EOF,
	})
	return scannedSyntax{tokens: state.tokens, comments: state.comments, recoveries: state.recoveries}
}

type syntaxScan struct {
	source     string
	input      []byte
	options    []scanner.Option
	tokens     []lexicalToken
	comments   []Comment
	recoveries []Recovery
	// cursor is the end of the last token or comment recorded.
	cursor int
	done   bool
}

// scanFrom runs one scanner over the source from base until it reaches the
// end or a lexical error, which it records before returning.
func (state *syntaxScan) scanFrom(base int) {
	lexer := scanner.New("", state.input[base:], state.options...)
	for {
		scanned := lexer.Scan()
		if scanned == nil {
			state.finish()
			return
		}
		switch scanned.Type {
		case token.EOF:
			state.finish()
			return
		case token.INVALID, token.UNFINISHED:
			start := base + scanned.Offset
			if scanned.Type == token.UNFINISHED {
				// The scanner reports an unfinished long bracket at the end
				// of the source rather than at its opening.
				start -= len(scanned.Lit)
			}
			state.recover(start, len(scanned.Lit), scanned.Type == token.UNFINISHED, lexer.ErrorMsg())
			return
		}
		start := base + scanned.Offset
		span := Span{Start: start, End: start + len(scanned.Lit)}
		state.scanTrivia(span.Start)
		recorded := lexicalToken{span: span, kind: tokenKindOf(scanned.Type), lexical: scanned.Type}
		// The compiler rejects these literals when it evaluates them, after
		// the scanner has accepted their shape.
		switch scanned.Type {
		case token.NUMDEC, token.NUMHEX:
			if _, err := ast.NewNumber(scanned); err != nil {
				recorded.malformed = true
				state.malformedToken(span, "malformed number")
			}
		case token.STRING:
			if literal, err := ast.NewString(scanned); err != nil {
				recorded.malformed = true
				state.malformedToken(span, err.Error())
			} else {
				recorded.decoded = new(string(literal.Val))
			}
		case token.LONGSTRING:
			recorded.decoded = new(string(ast.NewLongString(scanned).Val))
		}
		state.tokens = append(state.tokens, recorded)
		state.cursor = span.End
	}
}

func (state *syntaxScan) finish() {
	state.scanTrivia(len(state.source))
	state.cursor = len(state.source)
	state.done = true
}

func (state *syntaxScan) malformedToken(span Span, message string) {
	state.recoveries = append(state.recoveries, Recovery{Kind: RecoveryMalformedToken, Span: span, Message: message})
}

// recover records the text the scanner rejected at start as a token or
// comment of its own and leaves the cursor after it, where scanning resumes.
// An unfinished literal keeps all the text that belongs to it, so that the
// delimiters inside it do not become syntax.
func (state *syntaxScan) recover(start, length int, unfinished bool, message string) {
	state.scanTrivia(start)
	rejected := state.source[start : start+length]
	recorded := lexicalToken{malformed: true}
	end := start + length
	switch {
	case strings.HasPrefix(rejected, "--"):
		span := Span{Start: start, End: len(state.source)}
		state.comments = append(state.comments, Comment{Span: span, Long: true, Unterminated: true})
		state.malformedToken(span, "unfinished long comment")
		state.cursor = span.End
		state.done = true
		return
	case unfinished:
		recorded.kind, recorded.lexical = TokenString, token.LONGSTRING
		recorded.unterminated = true
		end = len(state.source)
		message = "unfinished long string"
	case rejected != "" && (rejected[0] == '"' || rejected[0] == '\''):
		recorded.kind, recorded.lexical = TokenString, token.STRING
		var closed bool
		end, closed = shortStringEnd(state.source, start)
		recorded.unterminated = !closed
	case rejected != "" && rejected[0] == '[':
		// A long bracket that never opens, such as "[=x": only the bracket
		// and its level are unusable.
		end = start + 1
		for end < len(state.source) && state.source[end] == '=' {
			end++
		}
	case startsNumber(rejected):
		recorded.kind, recorded.lexical = TokenNumber, token.NUMDEC
		end = identifierEnd(state.source, end)
	case rejected != "" && isIdentifierByte(rejected[0]) && state.extendNumber(start, message):
		return
	}
	if end <= start {
		_, width := utf8.DecodeRuneInString(state.source[start:])
		end = start + max(width, 1)
	}
	span := Span{Start: start, End: end}
	state.tokens = append(state.tokens, recorded.at(span))
	state.malformedToken(span, message)
	state.cursor = end
	state.done = end >= len(state.source)
}

func (recorded lexicalToken) at(span Span) lexicalToken {
	recorded.span = span
	return recorded
}

// extendNumber handles a letter directly after a number, such as "3x": the
// scanner has already produced the number, which absorbs the letters.
func (state *syntaxScan) extendNumber(start int, message string) bool {
	if len(state.tokens) == 0 {
		return false
	}
	previous := &state.tokens[len(state.tokens)-1]
	if previous.kind != TokenNumber || previous.span.End != start {
		return false
	}
	previous.span.End = identifierEnd(state.source, start)
	if !previous.malformed {
		previous.malformed = true
		state.malformedToken(previous.span, message)
	} else {
		state.recoveries[len(state.recoveries)-1].Span = previous.span
	}
	state.cursor = previous.span.End
	state.done = state.cursor >= len(state.source)
	return true
}

// scanTrivia records the comments between the cursor and end, which the
// scanner has consumed as whitespace and complete comments.
func (state *syntaxScan) scanTrivia(end int) {
	offset := state.cursor
	for offset < end {
		if !strings.HasPrefix(state.source[offset:end], "--") {
			offset++
			continue
		}
		comment := Comment{Span: Span{Start: offset, End: end}}
		if level, ok := longBracketLevel(state.source[offset+2 : end]); ok {
			comment.Long = true
			closing := "]" + strings.Repeat("=", level) + "]"
			body := offset + 2 + level + 2
			if index := strings.Index(state.source[body:end], closing); index >= 0 {
				comment.Span.End = body + index + len(closing)
			}
		} else if index := strings.IndexAny(state.source[offset:end], "\r\n"); index >= 0 {
			comment.Span.End = offset + index
		}
		state.comments = append(state.comments, comment)
		offset = comment.Span.End
	}
	state.cursor = max(state.cursor, end)
}

// longBracketLevel reports whether text starts with an opening long bracket
// "[", any number of "=", "[" and returns the number of "=".
func longBracketLevel(text string) (int, bool) {
	if !strings.HasPrefix(text, "[") {
		return 0, false
	}
	level := 0
	for 1+level < len(text) && text[1+level] == '=' {
		level++
	}
	if 1+level < len(text) && text[1+level] == '[' {
		return level, true
	}
	return 0, false
}

// shortStringEnd returns the end of the quoted string that starts at start
// and that the scanner rejected: after its closing quote, or else at the end
// of its line. Escaped quotes and escaped line breaks do not end it.
func shortStringEnd(source string, start int) (end int, closed bool) {
	quote := source[start]
	offset := start + 1
	for offset < len(source) {
		current := source[offset]
		switch {
		case current == quote:
			return offset + 1, true
		case current == '\n' || current == '\r':
			return offset, false
		case current != '\\':
			offset++
		case offset+1 >= len(source):
			return len(source), false
		case source[offset+1] == '\n' || source[offset+1] == '\r':
			offset = lineBreakEnd(source, offset+1)
		case source[offset+1] == 'z':
			offset += 2
			for offset < len(source) && strings.IndexByte(" \t\n\r\v\f", source[offset]) >= 0 {
				offset++
			}
		default:
			offset += 2
		}
	}
	return len(source), false
}

// lineBreakEnd returns the offset after the line break at offset, reading
// "\r\n" and "\n\r" as one break as the scanner does.
func lineBreakEnd(source string, offset int) int {
	if offset+1 < len(source) {
		following := source[offset+1]
		if (following == '\n' || following == '\r') && following != source[offset] {
			return offset + 2
		}
	}
	return offset + 1
}

func startsNumber(text string) bool {
	if text == "" {
		return false
	}
	if isDecimalByte(text[0]) {
		return true
	}
	return text[0] == '.' && len(text) > 1 && isDecimalByte(text[1])
}

func isDecimalByte(value byte) bool {
	return value >= '0' && value <= '9'
}

func isIdentifierByte(value byte) bool {
	return isDecimalByte(value) || value == '_' || (value >= 'a' && value <= 'z') || (value >= 'A' && value <= 'Z')
}

func identifierEnd(source string, offset int) int {
	for offset < len(source) && isIdentifierByte(source[offset]) {
		offset++
	}
	return offset
}

func tokenKindOf(lexical token.Type) TokenKind {
	switch {
	case lexical == token.IDENT:
		return TokenIdentifier
	case lexical == token.NUMDEC || lexical == token.NUMHEX:
		return TokenNumber
	case lexical == token.STRING || lexical == token.LONGSTRING:
		return TokenString
	case lexical >= token.KwBreak && lexical <= token.KwReturn, lexical == token.KwAnd, lexical == token.KwOr:
		return TokenKeyword
	case lexical == token.INVALID || lexical == token.UNFINISHED || lexical == token.EOF:
		return TokenInvalid
	}
	return TokenPunctuation
}
