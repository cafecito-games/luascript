package analysis

import (
	"errors"
	"fmt"
	"iter"
	"sort"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

// DefaultMaxSyntaxDepth is the default bound on nested syntax levels in a
// syntax snapshot, the same number of levels the compiler allows.
const DefaultMaxSyntaxDepth = 400

// ErrInvalidSyntaxOptions reports syntax options with a negative limit.
var ErrInvalidSyntaxOptions = errors.New("invalid syntax options")

// SourceTooLargeError reports source that exceeds the active byte limit. No
// snapshot is built for such source and none of it is analyzed.
type SourceTooLargeError struct {
	// Limit is the active maximum source size in bytes.
	Limit int
	// Actual is the size of the rejected source in bytes.
	Actual int
}

func (limitError *SourceTooLargeError) Error() string {
	return fmt.Sprintf("source is %d bytes, over the limit of %d bytes", limitError.Actual, limitError.Limit)
}

// SyntaxOptions configures a syntax snapshot.
type SyntaxOptions struct {
	// ReservedGlobal treats "global" as a reserved keyword, as the compile
	// option of the same name does.
	ReservedGlobal bool
	// MaxSourceBytes bounds the source size. Zero uses
	// luascript.DefaultMaxSourceBytes.
	MaxSourceBytes int
	// MaxDepth bounds nested syntax levels: blocks, function bodies, table
	// constructors, bracketed expressions and operands of unary and
	// right-associative operators. Zero uses DefaultMaxSyntaxDepth. Chains
	// that the grammar reads left to right, such as "a + b + c", "a.b.c" and
	// "f()()", cost no levels however long they are. Their nodes nest on the
	// left to a depth only the source size bounds.
	MaxDepth int
}

func (options SyntaxOptions) withDefaults() (SyntaxOptions, error) {
	if options.MaxSourceBytes < 0 {
		return options, fmt.Errorf("%w: MaxSourceBytes must not be negative", ErrInvalidSyntaxOptions)
	}
	if options.MaxDepth < 0 {
		return options, fmt.Errorf("%w: MaxDepth must not be negative", ErrInvalidSyntaxOptions)
	}
	if options.MaxSourceBytes == 0 {
		options.MaxSourceBytes = luascript.DefaultMaxSourceBytes
	}
	if options.MaxDepth == 0 {
		options.MaxDepth = DefaultMaxSyntaxDepth
	}
	return options, nil
}

// TokenKind classifies a token.
type TokenKind int

const (
	// TokenInvalid is text that starts no token, such as a stray character.
	TokenInvalid TokenKind = iota
	// TokenIdentifier is a name. It includes "global" unless that word is
	// reserved by the snapshot options.
	TokenIdentifier
	// TokenKeyword is a reserved word.
	TokenKeyword
	// TokenNumber is a numeric literal.
	TokenNumber
	// TokenString is a short or long string literal.
	TokenString
	// TokenPunctuation is an operator or delimiter.
	TokenPunctuation
)

var tokenKindNames = [...]string{
	TokenInvalid:     "Invalid",
	TokenIdentifier:  "Identifier",
	TokenKeyword:     "Keyword",
	TokenNumber:      "Number",
	TokenString:      "String",
	TokenPunctuation: "Punctuation",
}

func (kind TokenKind) String() string {
	if kind < 0 || int(kind) >= len(tokenKindNames) {
		return fmt.Sprintf("TokenKind(%d)", int(kind))
	}
	return tokenKindNames[kind]
}

// Token is one lexical token of a snapshot. Tokens never overlap, are ordered
// by position and exclude whitespace and comments.
type Token struct {
	Kind TokenKind
	// Span is the token's byte range in the snapshot source.
	Span Span
	// Text is the token's source text.
	Text string
	// Malformed marks a literal the compiler rejects, such as an unfinished
	// string or a number without digits. Its span still covers the text that
	// belongs to the literal, so delimiters inside it are not syntax.
	Malformed bool
}

// Comment is one comment of a snapshot.
type Comment struct {
	// Span covers the comment from its leading dashes, without the line
	// terminator that ends a short comment.
	Span Span
	// Long marks a comment delimited by long brackets, which can span lines.
	Long bool
	// Unterminated marks a long comment that reaches the end of the source
	// without its closing bracket.
	Unterminated bool
}

// RecoveryKind classifies a point where a snapshot departs from the strict
// grammar.
type RecoveryKind int

const (
	// RecoveryMissing marks required syntax that is absent. The span is the
	// zero-width point where it belongs.
	RecoveryMissing RecoveryKind = iota + 1
	// RecoveryUnexpected marks tokens that fit no syntax at their position.
	RecoveryUnexpected
	// RecoveryMalformedToken marks text the scanner rejects.
	RecoveryMalformedToken
	// RecoveryDepthLimit marks syntax left unparsed because it nests deeper
	// than SyntaxOptions.MaxDepth.
	RecoveryDepthLimit
)

var recoveryKindNames = [...]string{
	RecoveryMissing:        "Missing",
	RecoveryUnexpected:     "Unexpected",
	RecoveryMalformedToken: "MalformedToken",
	RecoveryDepthLimit:     "DepthLimit",
}

func (kind RecoveryKind) String() string {
	if kind <= 0 || int(kind) >= len(recoveryKindNames) {
		return fmt.Sprintf("RecoveryKind(%d)", int(kind))
	}
	return recoveryKindNames[kind]
}

// Recovery records one point where the tolerant parser departed from the
// strict grammar to keep the surrounding syntax usable. Recoveries describe
// the shape of the snapshot. They are not compile diagnostics, which come
// from the compiler itself.
type Recovery struct {
	Kind RecoveryKind
	// Span is the affected source: skipped or malformed text, or the
	// zero-width point where missing syntax belongs.
	Span Span
	// Message describes the recovery, for example "expected 'end'".
	Message string
}

// SyntaxSnapshot is an immutable, tolerant syntax view of one source text.
// It keeps every token and the statements around incomplete or invalid
// syntax, which the strict compiler discards. A snapshot is safe for
// concurrent use and shares no state with other snapshots.
//
// The snapshot follows the compiler's grammar: it records no recovery for
// source the compiler's parser accepts, where the tree mirrors that parse,
// and at least one for source that parser rejects. Nesting limits are the one
// exception. The compiler counts syntax levels its own way, so very deeply
// nested source can pass one limit and not the other; DepthLimitExceeded
// reports when the snapshot's own limit applied.
type SyntaxSnapshot struct {
	source           string
	sourceMap        *SourceMap
	options          SyntaxOptions
	tokens           []lexicalToken
	comments         []Comment
	recoveries       []Recovery
	root             *Node
	missing          []*Node
	depthLimitHit    bool
	significantCount int
}

// ParseSyntax builds the syntax snapshot of source. It fails without a
// snapshot when the options are invalid, when source exceeds
// options.MaxSourceBytes (with a *SourceTooLargeError) or when source is not
// valid UTF-8 (with ErrSourceNotUTF8). Incomplete or invalid Lua is not a
// failure: it is recovered and recorded in the snapshot. The snapshot keeps
// its own copy of source.
func ParseSyntax(source []byte, options SyntaxOptions) (*SyntaxSnapshot, error) {
	options, err := options.withDefaults()
	if err != nil {
		return nil, err
	}
	if len(source) > options.MaxSourceBytes {
		return nil, &SourceTooLargeError{Limit: options.MaxSourceBytes, Actual: len(source)}
	}
	if err := validateUTF8(source); err != nil {
		return nil, err
	}
	text := string(source)
	snapshot := &SyntaxSnapshot{
		source:    text,
		sourceMap: newSourceMap(text),
		options:   options,
	}
	scanned := scanSyntaxTokens(text, options.ReservedGlobal)
	snapshot.tokens = scanned.tokens
	snapshot.comments = scanned.comments
	snapshot.significantCount = len(scanned.tokens) - 1

	parser := newSyntaxParser(snapshot, scanned.recoveries)
	snapshot.root = parser.parseChunk()
	snapshot.missing = parser.missing
	snapshot.depthLimitHit = parser.depthLimitHit
	snapshot.recoveries = parser.recoveries
	sort.SliceStable(snapshot.recoveries, func(left, right int) bool {
		first, second := snapshot.recoveries[left], snapshot.recoveries[right]
		if first.Span.Start != second.Span.Start {
			return first.Span.Start < second.Span.Start
		}
		return first.Span.End < second.Span.End
	})
	return snapshot, nil
}

// Source returns the snapshot's source text.
func (snapshot *SyntaxSnapshot) Source() string {
	return snapshot.source
}

// SourceMap returns the position conversions for the snapshot's source.
func (snapshot *SyntaxSnapshot) SourceMap() *SourceMap {
	return snapshot.sourceMap
}

// Options returns the options the snapshot was built with, with defaults
// resolved.
func (snapshot *SyntaxSnapshot) Options() SyntaxOptions {
	return snapshot.options
}

// Root returns the chunk node that spans the whole tree.
func (snapshot *SyntaxSnapshot) Root() *Node {
	return snapshot.root
}

// Complete reports whether the snapshot records no recovery. It says
// nothing about errors the compiler finds after parsing.
func (snapshot *SyntaxSnapshot) Complete() bool {
	return len(snapshot.recoveries) == 0
}

// DepthLimitExceeded reports whether syntax was left unparsed because it
// nests deeper than the snapshot's MaxDepth. The tokens are still complete.
func (snapshot *SyntaxSnapshot) DepthLimitExceeded() bool {
	return snapshot.depthLimitHit
}

// RecoveryCount returns the number of recorded recoveries.
func (snapshot *SyntaxSnapshot) RecoveryCount() int {
	return len(snapshot.recoveries)
}

// Recoveries returns the recorded recoveries ordered by position.
func (snapshot *SyntaxSnapshot) Recoveries() iter.Seq[Recovery] {
	return func(yield func(Recovery) bool) {
		for _, recovery := range snapshot.recoveries {
			if !yield(recovery) {
				return
			}
		}
	}
}

// TokenCount returns the number of tokens.
func (snapshot *SyntaxSnapshot) TokenCount() int {
	return snapshot.significantCount
}

// Token returns the token at index, which must be in [0, TokenCount()).
func (snapshot *SyntaxSnapshot) Token(index int) Token {
	if index < 0 || index >= snapshot.significantCount {
		panic(fmt.Sprintf("analysis: token index %d out of range [0, %d)", index, snapshot.significantCount))
	}
	return snapshot.publicToken(index)
}

func (snapshot *SyntaxSnapshot) publicToken(index int) Token {
	lexical := snapshot.tokens[index]
	return Token{
		Kind:      lexical.kind,
		Span:      lexical.span,
		Text:      snapshot.source[lexical.span.Start:lexical.span.End],
		Malformed: lexical.malformed,
	}
}

// Tokens returns every token with its index, ordered by position.
func (snapshot *SyntaxSnapshot) Tokens() iter.Seq2[int, Token] {
	return snapshot.tokenRange(0, snapshot.significantCount)
}

func (snapshot *SyntaxSnapshot) tokenRange(first, end int) iter.Seq2[int, Token] {
	return func(yield func(int, Token) bool) {
		for index := first; index < end; index++ {
			if !yield(index, snapshot.publicToken(index)) {
				return
			}
		}
	}
}

// TokenAt returns the index of the token whose span contains offset. The end
// of a token belongs to the text after it, so the offset between two adjacent
// tokens selects the second.
func (snapshot *SyntaxSnapshot) TokenAt(offset int) (int, bool) {
	index := sort.Search(snapshot.significantCount, func(candidate int) bool {
		return snapshot.tokens[candidate].span.End > offset
	})
	if index < snapshot.significantCount && snapshot.tokens[index].span.Contains(offset) {
		return index, true
	}
	return 0, false
}

// TokenEndingAt returns the index of the token that ends exactly at offset,
// which is the token a cursor at offset has just completed.
func (snapshot *SyntaxSnapshot) TokenEndingAt(offset int) (int, bool) {
	index := sort.Search(snapshot.significantCount, func(candidate int) bool {
		return snapshot.tokens[candidate].span.End >= offset
	})
	if index < snapshot.significantCount && snapshot.tokens[index].span.End == offset {
		return index, true
	}
	return 0, false
}

// CommentCount returns the number of comments.
func (snapshot *SyntaxSnapshot) CommentCount() int {
	return len(snapshot.comments)
}

// Comments returns every comment ordered by position.
func (snapshot *SyntaxSnapshot) Comments() iter.Seq[Comment] {
	return func(yield func(Comment) bool) {
		for _, comment := range snapshot.comments {
			if !yield(comment) {
				return
			}
		}
	}
}

// CommentAt returns the comment a cursor at offset is inside, where inserted
// text would become part of the comment. The start of a comment is outside
// it. The end of a short comment and of an unterminated long comment is
// inside, and the end of a closed long comment is outside.
func (snapshot *SyntaxSnapshot) CommentAt(offset int) (Comment, bool) {
	index := sort.Search(len(snapshot.comments), func(candidate int) bool {
		return snapshot.comments[candidate].Span.End >= offset
	})
	if index == len(snapshot.comments) {
		return Comment{}, false
	}
	comment := snapshot.comments[index]
	if comment.Span.Start >= offset {
		return Comment{}, false
	}
	if offset == comment.Span.End && comment.Long && !comment.Unterminated {
		return Comment{}, false
	}
	return comment, true
}

// Text returns the source text of span.
func (snapshot *SyntaxSnapshot) Text(span Span) (string, error) {
	if span.End < span.Start {
		return "", fmt.Errorf("%w: [%d, %d)", ErrInvalidSpan, span.Start, span.End)
	}
	if err := snapshot.sourceMap.CheckOffset(span.Start); err != nil {
		return "", err
	}
	if err := snapshot.sourceMap.CheckOffset(span.End); err != nil {
		return "", err
	}
	return snapshot.source[span.Start:span.End], nil
}

// NodeAt returns the innermost node at offset. A missing node placed exactly
// at offset wins, so a cursor directly after "ctx.player." finds the absent
// member name. Otherwise the result is the deepest node whose half-open span
// contains offset, or the root when no narrower node does. It returns nil
// when offset is outside the source.
func (snapshot *SyntaxSnapshot) NodeAt(offset int) *Node {
	if offset < 0 || offset > len(snapshot.source) {
		return nil
	}
	index := sort.Search(len(snapshot.missing), func(candidate int) bool {
		return snapshot.missing[candidate].span.Start >= offset
	})
	if index < len(snapshot.missing) && snapshot.missing[index].span.Start == offset {
		return snapshot.missing[index]
	}
	current := snapshot.root
	for {
		children := current.children
		next := sort.Search(len(children), func(candidate int) bool {
			return children[candidate].span.End > offset
		})
		if next == len(children) || !children[next].span.Contains(offset) {
			return current
		}
		current = children[next]
	}
}
