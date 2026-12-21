package analysis

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cafecito-games/luascript/internal/luastrings"
)

const (
	// DefaultMaxCompletionItems is the number of items a completion list
	// holds when CompletionOptions.MaxItems is zero.
	DefaultMaxCompletionItems = 1000
	// MaxCompletionItems is the largest CompletionOptions.MaxItems accepted.
	MaxCompletionItems = 10000
)

// CompletionItemKind classifies a completion item. The values are the
// protocol's.
type CompletionItemKind int

const (
	// CompletionKindMethod is a colon method of a host object type.
	CompletionKindMethod CompletionItemKind = 2
	// CompletionKindFunction is anything else callable: a function-valued
	// global or field, a builtin function, a document function, and an
	// entry offered for definition.
	CompletionKindFunction CompletionItemKind = 3
	// CompletionKindField is a dot field of an object type, a document
	// context field or a field of a document table.
	CompletionKindField CompletionItemKind = 5
	// CompletionKindVariable is a local, a parameter or a host global.
	CompletionKindVariable CompletionItemKind = 6
	// CompletionKindModule is a sandbox library or the global environment.
	CompletionKindModule CompletionItemKind = 9
	// CompletionKindEnum is a host global that is a symbol set namespace.
	CompletionKindEnum CompletionItemKind = 13
	// CompletionKindKeyword is a reserved word.
	CompletionKindKeyword CompletionItemKind = 14
	// CompletionKindEnumMember is a member of a symbol set or a literal choice.
	CompletionKindEnumMember CompletionItemKind = 20
	// CompletionKindConstant is a sandbox value such as math.pi.
	CompletionKindConstant CompletionItemKind = 21
)

// InsertTextFormat says how a client reads inserted text. The values are
// the protocol's.
type InsertTextFormat int

const (
	// InsertTextPlain is text inserted as written.
	InsertTextPlain InsertTextFormat = 1
	// InsertTextSnippet is text in the protocol's snippet syntax, where
	// "$0" marks the final cursor position.
	InsertTextSnippet InsertTextFormat = 2
)

// CompletionOptions carries what a client negotiated and the size bound of
// one completion request. The zero value suits a client that announced
// nothing: no snippets, plain text documentation and the default bound.
type CompletionOptions struct {
	// SnippetSupport reports that the client inserts snippet syntax. Without
	// it every item is plain text.
	SnippetSupport bool
	// DocumentationFormat is the format of each item's documentation. Empty
	// means MarkupPlainText.
	DocumentationFormat MarkupKind
	// MaxItems bounds the list. Zero uses DefaultMaxCompletionItems. It can
	// be at most MaxCompletionItems.
	MaxItems int
}

// CompletionList is the answer to a completion request. It encodes as the
// protocol's CompletionList.
type CompletionList struct {
	// IsIncomplete reports that candidates are missing from Items, so the
	// client must ask again when the typed text changes rather than filter
	// this list: MaxItems cut the list, or the analysis exhausted a budget
	// and may not have resolved every name.
	IsIncomplete bool `json:"isIncomplete"`
	// Items are the candidates, best first. It is never nil.
	Items []CompletionItem `json:"items"`
}

// CompletionLabelDetails is the text a client shows next to a label.
type CompletionLabelDetails struct {
	// Detail follows the label directly: the parameter list of something
	// callable, such as "(item, count)".
	Detail string `json:"detail,omitempty"`
	// Description is set apart from the label: the document detail of a
	// symbol or context field, the result types of something callable, the
	// type of a value, or "entry".
	Description string `json:"description,omitempty"`
}

// CompletionItem is one candidate. It encodes as a protocol CompletionItem.
type CompletionItem struct {
	// Label is the text shown and filtered on. It equals TextEdit.NewText
	// except for an entry, whose new text continues into a definition.
	Label        string                  `json:"label"`
	LabelDetails *CompletionLabelDetails `json:"labelDetails,omitempty"`
	Kind         CompletionItemKind      `json:"kind"`
	// Detail is one line about the candidate: the detail a document gives a
	// symbol or context field, otherwise the declaration's display
	// signature, otherwise a signature derived from its types. It is empty
	// for a keyword.
	Detail string `json:"detail,omitempty"`
	// Documentation is the declaration's summary and documentation in the
	// requested format, or nil when it has neither.
	Documentation *MarkupContent `json:"documentation,omitempty"`
	// SortText orders the items as Items lists them: the zero-padded
	// position of the item in the list.
	SortText         string           `json:"sortText"`
	InsertTextFormat InsertTextFormat `json:"insertTextFormat"`
	// TextEdit replaces the identifier or literal the cursor touches, or inserts at the
	// cursor when it touches none. Every item of a list has the same range.
	TextEdit TextEdit `json:"textEdit"`
}

// Completion returns the names that can be written at a cursor, given as a
// byte offset into the view's source.
//
// After "." it lists the dot members of the receiver and after ":" its
// methods. After the dot of "function module." it lists only the profile
// entries the module table does not define yet, each inserting its name,
// parameters, a body and "end". Anywhere else an expression or statement
// can start it lists, in this order: the expected quoted string literals,
// the symbols of the set the position
// expects, qualified by the global that names the set, in the set's
// declaration order; the bindings in scope, nearest first; the host
// globals by name; the sandbox globals by name; the keywords by name.
// Members keep the order of SemanticView.Members: symbols in declaration
// order, everything else by name.
//
// A declaration is left out when its gate fails under the document's
// conditions, when the profile excludes it, when a local of the same name
// shadows it, and when calling it would be a forbidden-effect at the cursor
// (SemanticView.ForbiddenEffectsAt). Inside a single-line string it lists
// only expected literal choices. Nothing is listed inside a comment or a
// number, where a name is being declared, and after an unknown receiver.
//
// Every item replaces the whole identifier or literal the cursor touches.
// For an unterminated string, only the prefix through the cursor is replaced.
// The client filters the list on the text already typed, unless
// there are more candidates than options.MaxItems: then only candidates
// that contain the typed characters in order, ignoring case, are kept, the
// rest is cut at the limit, and IsIncomplete is set.
//
// It fails for an offset outside the source or inside a UTF-8 sequence and
// for invalid options. The result depends only on the view, the offset and
// the options.
func (view *SemanticView) Completion(offset int, options CompletionOptions) (*CompletionList, error) {
	if err := view.checkCursor(offset); err != nil {
		return nil, err
	}
	format, err := resolveMarkupKind(options.DocumentationFormat)
	if err != nil {
		return nil, err
	}
	limit := options.MaxItems
	switch {
	case limit < 0 || limit > MaxCompletionItems:
		return nil, fmt.Errorf("%w: MaxItems %d is outside 0 to %d", ErrInvalidQueryOptions, limit, MaxCompletionItems)
	case limit == 0:
		limit = DefaultMaxCompletionItems
	}

	request := completionRequest{view: view, offset: offset, format: format, snippets: options.SnippetSupport}
	request.cursor = view.cursorWord(offset)
	var items []CompletionItem
	if !request.cursor.inert {
		items = request.candidates()
	}

	list := &CompletionList{IsIncomplete: !view.Complete()}
	if len(items) > limit {
		list.IsIncomplete = true
		typed := view.snapshot.source[request.cursor.replace.Start:offset]
		kept := items[:0]
		for _, item := range items {
			if containsInOrder(item.Label, typed) {
				kept = append(kept, item)
			}
		}
		items = kept[:min(len(kept), limit)]
	}
	replaced := view.rangeOf(request.cursor.replace)
	list.Items = make([]CompletionItem, len(items))
	for index, item := range items {
		item.SortText = fmt.Sprintf("%05d", index)
		item.TextEdit.Range = replaced
		list.Items[index] = item
	}
	return list, nil
}

// CompletionRange returns the range every item of Completion at offset
// replaces: the identifier, keyword or string with literal choices the cursor
// touches, or the empty range at the cursor when it touches none. A
// host that adds its own candidates to a list uses it to edit the same
// text.
//
// It fails for an offset outside the source or inside a UTF-8 sequence.
func (view *SemanticView) CompletionRange(offset int) (Range, error) {
	if err := view.checkCursor(offset); err != nil {
		return Range{}, err
	}
	return view.rangeOf(view.cursorWord(offset).replace), nil
}

// containsInOrder reports whether text holds the characters of typed in
// order, ignoring case, which is the loosest match a client filter makes.
func containsInOrder(text, typed string) bool {
	for _, wanted := range typed {
		wanted = unicode.ToLower(wanted)
		for {
			if text == "" {
				return false
			}
			found, size := utf8.DecodeRuneInString(text)
			text = text[size:]
			if unicode.ToLower(found) == wanted {
				break
			}
		}
	}
	return true
}

// cursorWord is the lexical surroundings of a cursor.
type cursorWord struct {
	// replace is the identifier, keyword or literal the cursor touches, or the empty
	// span at the cursor.
	replace Span
	// word is the index of the token replace covers, or -1.
	word int
	// literals holds the only choices allowed inside a string token.
	literals []string
	// previous is the index of the last token before replace, or -1.
	previous int
	// inert marks a cursor inside a comment, a string or a number, where no
	// name can be written.
	inert bool
}

// cursorWord finds the word a cursor touches. A word that the cursor is
// inside or directly after wins. An identifier that starts at the cursor is
// touched as well, so inserting before a name replaces it. A keyword that
// starts at the cursor is not, because it belongs to what follows.
func (view *SemanticView) cursorWord(offset int) cursorWord {
	snapshot := view.snapshot
	cursor := cursorWord{replace: Span{Start: offset, End: offset}, word: -1, previous: -1}
	if _, inside := snapshot.CommentAt(offset); inside {
		cursor.inert = true
		return cursor
	}
	starting := -1
	if index, ok := snapshot.TokenAt(offset); ok {
		lexical := snapshot.Token(index)
		if lexical.Kind == TokenString && cursor.selectLiteral(view, index) {
			return cursor
		}
		switch {
		case lexical.Span.Start == offset:
			starting = index
		case lexical.Kind == TokenIdentifier || lexical.Kind == TokenKeyword:
			cursor.word = index
		case lexical.Kind == TokenString || lexical.Kind == TokenNumber || lexical.Kind == TokenInvalid:
			cursor.inert = true
			return cursor
		}
	}
	if cursor.word < 0 {
		if index, ok := snapshot.TokenEndingAt(offset); ok {
			lexical := snapshot.Token(index)
			if lexical.Kind == TokenString && cursor.selectLiteral(view, index) {
				return cursor
			}
			switch {
			case lexical.Kind == TokenIdentifier || lexical.Kind == TokenKeyword:
				cursor.word = index
			case lexical.Kind == TokenNumber || lexical.Malformed:
				// Typing here continues the number, or the literal that
				// never closed.
				cursor.inert = true
				return cursor
			}
		}
	}
	if cursor.word < 0 && starting >= 0 && snapshot.Token(starting).Kind == TokenIdentifier {
		cursor.word = starting
	}
	if cursor.word >= 0 {
		cursor.replace = snapshot.Token(cursor.word).Span
	}
	if previous, ok := view.tokenBefore(cursor.replace.Start); ok {
		cursor.previous = previous
	}
	return cursor
}

// Completion edits in the protocol must replace a single line.
func (cursor *cursorWord) selectLiteral(view *SemanticView, index int) bool {
	token := view.snapshot.tokens[index]
	_, choices := view.literalExpectation(index)
	span := token.span
	if token.unterminated {
		// Recovery may have swallowed the rest of the statement.
		span.End = cursor.replace.End
	}
	if len(choices) == 0 || strings.ContainsAny(view.snapshot.source[span.Start:span.End], "\r\n") {
		return false
	}
	cursor.replace, cursor.word, cursor.literals = span, index, choices
	return true
}

// Keep a short string's quote style. Use double quotes for new strings
// and when replacing a long bracket literal.
func literalQuote(first byte) byte {
	if first == '\'' {
		return '\''
	}
	return '"'
}

func literalItems(choices []string, quote byte) []CompletionItem {
	var items []CompletionItem
	for _, choice := range choices {
		items = append(items, plainItem(luastrings.Quote(choice, quote), CompletionKindEnumMember))
	}
	return items
}

type completionRequest struct {
	view     *SemanticView
	offset   int
	cursor   cursorWord
	format   MarkupKind
	snippets bool
	inline   *inlinePreview
}

func (request *completionRequest) candidates() []CompletionItem {
	view := request.view
	if len(request.cursor.literals) > 0 {
		quote := literalQuote(view.snapshot.source[request.cursor.replace.Start])
		return literalItems(request.cursor.literals, quote)
	}
	if request.cursor.previous >= 0 {
		previous := view.snapshot.Token(request.cursor.previous)
		if previous.Kind == TokenPunctuation && (previous.Text == "." || previous.Text == ":") {
			return request.memberCandidates(view.tokenOwner(request.cursor.previous), previous.Text == ":")
		}
	}
	if request.declaresName() {
		return nil
	}
	return request.scopeCandidates()
}

// memberCandidates lists what can follow the "." or ":" that access owns.
func (request *completionRequest) memberCandidates(access *Node, colon bool) []CompletionItem {
	view := request.view
	switch {
	case access.kind == NodeMemberExpression && !colon:
		if access.role == RoleTarget && access.parent.kind == NodeFunctionStatement {
			return request.entryCandidates(access)
		}
	case access.kind == NodeMethodCallExpression && colon:
	default:
		// The name of "function target:name" is a new method, and a
		// separator that recovery left in no access has no receiver.
		return nil
	}
	receiver := view.ValueOf(access.ChildWithRole(RoleObject))
	// The string library is reached through a string value as methods and
	// through its own table as fields.
	stringValue := receiver.kind == ValueTyped
	var items []CompletionItem
	for _, member := range view.Members(receiver) {
		if !request.offered(member) || !request.writable(member.name) {
			continue
		}
		var field TableField
		method := member.kind == MemberMethod
		switch member.kind {
		case MemberBuiltin:
			_, callable := builtinCallable(member)
			if stringValue && !callable {
				continue
			}
			method = stringValue
		case MemberTableField:
			field, _ = receiver.table.Field(member.name)
			if colon && field.Value.kind != ValueFunction {
				continue
			}
			method = colon
		}
		if method != colon {
			continue
		}
		if member.kind == MemberTableField {
			items = append(items, tableFieldItem(field))
		} else {
			items = append(items, request.memberItem(member))
		}
	}
	return items
}

// offered applies the gates every host and sandbox declaration passes
// before it is suggested: its availability under the document's conditions
// and the effect policy of the entries that reach the cursor. Excluded
// builtins never get this far, because the narrowed catalog omits them.
func (request *completionRequest) offered(member *Member) bool {
	return member.available && len(request.view.ForbiddenEffectsAt(request.offset, member)) == 0
}

// writable reports whether name can follow "." or ":" as written. A table
// key that is a reserved word or no identifier at all needs an index
// expression, which a replacement of the identifier cannot produce.
func (request *completionRequest) writable(name string) bool {
	if !isIdentifierName(name) {
		return false
	}
	_, reserved := slices.BinarySearch(completionKeywords(request.view.snapshot.Options().ReservedGlobal), name)
	return !reserved
}

// declaresName reports whether the cursor is where a new name is written
// rather than an existing one used: a local, a parameter, a loop variable,
// a label, a table field name or an attribute.
func (request *completionRequest) declaresName() bool {
	view := request.view
	snapshot := view.snapshot
	cursor := request.cursor
	if cursor.word >= 0 && snapshot.Token(cursor.word).Kind == TokenIdentifier {
		owner := view.tokenOwner(cursor.word)
		return owner.kind == NodeName || owner.kind == NodeAttribute
	}
	if cursor.previous < 0 {
		return false
	}
	previous := snapshot.Token(cursor.previous)
	switch previous.Kind {
	case TokenKeyword:
		switch previous.Text {
		case "local", "global", "function", "for", "goto":
			return true
		}
		return false
	case TokenPunctuation:
	default:
		return false
	}
	if previous.Text == "::" {
		return true
	}
	owner := view.tokenOwner(cursor.previous)
	switch owner.kind {
	case NodeParameterList:
		return previous.Text == "(" || previous.Text == ","
	case NodeLocalStatement, NodeGlobalStatement:
		return previous.Text == "," && !ownsTokenBefore(owner, cursor.previous, "=")
	case NodeGenericForStatement:
		return previous.Text == "," && !ownsTokenBefore(owner, cursor.previous, "in")
	}
	return false
}

// ownsTokenBefore reports whether node itself holds a token with text at an
// index below limit.
func ownsTokenBefore(node *Node, limit int, text string) bool {
	for index, owned := range node.OwnTokens() {
		if index >= limit {
			break
		}
		if owned.Text == text {
			return true
		}
	}
	return false
}

// scopeCandidates lists what a name in expression or statement position
// can refer to.
func (request *completionRequest) scopeCandidates() []CompletionItem {
	view := request.view
	visible := view.VisibleAt(request.offset)
	taken := make(map[string]bool, len(visible))
	for _, entry := range visible {
		taken[entry.Binding.name] = true
	}

	items := request.expectedCandidates(taken)
	for _, entry := range visible {
		if item, ok := request.bindingItem(entry.Binding); ok {
			items = append(items, item)
		}
	}
	for _, name := range sortedNames(view.members.profile.Globals) {
		if taken[name] {
			continue
		}
		taken[name] = true
		if member, _ := view.members.global(name); request.offered(member) {
			items = append(items, request.memberItem(member))
		}
	}
	for _, name := range view.members.catalog.Globals() {
		if taken[name] {
			continue
		}
		if member, ok := view.members.builtin(name); ok && request.offered(member) {
			items = append(items, request.memberItem(member))
		}
	}
	for _, keyword := range completionKeywords(view.snapshot.Options().ReservedGlobal) {
		items = append(items, plainItem(keyword, CompletionKindKeyword))
	}
	return items
}

// expectedCandidates lists the expected string choices and then the
// symbols of every set the cursor position
// expects, each written through the first available global, by name, that
// is the namespace of its set and that no local shadows.
func (request *completionRequest) expectedCandidates(shadowed map[string]bool) []CompletionItem {
	view := request.view
	expectation, ok := view.ExpectedAt(request.offset)
	if !ok {
		return nil
	}
	items := literalItems(view.expectedLiterals(expectation.Type), '"')
	for _, set := range expectedSets(expectation.Type) {
		namespace := ""
		for _, name := range sortedNames(view.members.profile.Globals) {
			if shadowed[name] {
				continue
			}
			global, _ := view.members.global(name)
			if global.declared.Kind() == TypeKindSet && global.declared.Set == set && request.offered(global) {
				namespace = name
				break
			}
		}
		if namespace == "" {
			continue
		}
		for _, declared := range view.members.setMembers(set) {
			symbol := view.members.symbol(set, declared)
			if !request.offered(symbol) || !request.writable(symbol.name) {
				continue
			}
			item := request.memberItem(symbol)
			item.Label = namespace + "." + symbol.name
			item.TextEdit.NewText = item.Label
			items = append(items, item)
		}
	}
	return items
}

// expectedSets lists the symbol sets a type admits a member of, in the
// order the type names them.
func expectedSets(expected Type) []string {
	var sets []string
	var collect func(expression Type)
	collect = func(expression Type) {
		switch expression.Kind() {
		case TypeKindSymbol:
			if !slices.Contains(sets, expression.Symbol) {
				sets = append(sets, expression.Symbol)
			}
		case TypeKindOptional:
			collect(*expression.Optional)
		case TypeKindUnion:
			for _, alternative := range expression.Union {
				collect(alternative)
			}
		}
	}
	collect(expected)
	return sets
}

func plainItem(name string, kind CompletionItemKind) CompletionItem {
	return CompletionItem{
		Label:            name,
		Kind:             kind,
		InsertTextFormat: InsertTextPlain,
		TextEdit:         TextEdit{NewText: name},
	}
}

func labelDetails(detail, description string) *CompletionLabelDetails {
	if detail == "" && description == "" {
		return nil
	}
	return &CompletionLabelDetails{Detail: detail, Description: description}
}

func bareParameterList(parameters []string) string {
	return "(" + strings.Join(parameters, ", ") + ")"
}

// memberItem builds the item of a host or sandbox declaration.
func (request *completionRequest) memberItem(member *Member) CompletionItem {
	item := plainItem(member.name, memberCompletionKind(request.view, member))
	if request.inline != nil {
		return request.inline.memberItem(item, directSignature(member))
	}
	item.Detail = member.detail
	if item.Detail == "" {
		item.Detail = headline(member)
	}
	item.Documentation = request.view.describeMember(member).prose(request.format)
	switch signature := directSignature(member); {
	case signature != nil:
		item.LabelDetails = labelDetails(bareParameterList(parameterNames(signature.Params)), typeList(signature.Returns))
	case member.kind == MemberBuiltin:
		if callable, ok := builtinCallable(member); ok {
			item.LabelDetails = labelDetails(callable.label[strings.IndexByte(callable.label, '('):], "")
		}
	case member.detail != "":
		item.LabelDetails = labelDetails("", member.detail)
	case member.kind != MemberSymbol && member.declared.Kind() != TypeKindInvalid:
		item.LabelDetails = labelDetails("", member.declared.String())
	}
	return item
}

func memberCompletionKind(view *SemanticView, member *Member) CompletionItemKind {
	switch member.kind {
	case MemberMethod:
		return CompletionKindMethod
	case MemberSymbol:
		return CompletionKindEnumMember
	case MemberBuiltin:
		switch view.members.catalog.entries[member.path].Kind {
		case CatalogFunction:
			return CompletionKindFunction
		case CatalogValue:
			return CompletionKindConstant
		}
		return CompletionKindModule
	}
	switch {
	case directSignature(member) != nil:
		return CompletionKindFunction
	case member.kind == MemberGlobal && member.declared.Kind() == TypeKindSet:
		return CompletionKindEnum
	case member.kind == MemberGlobal:
		return CompletionKindVariable
	}
	return CompletionKindField
}

// tableFieldItem builds the item of a field of a document table, which
// declares nothing beyond the value the analysis found for it.
func tableFieldItem(field TableField) CompletionItem {
	value := field.Value
	if value.kind == ValueFunction {
		item := plainItem(field.Name, CompletionKindFunction)
		item.Detail = "function " + functionCallable(value.function).label
		item.LabelDetails = labelDetails(bareParameterList(functionParameterNames(value.function, false)), "")
		return item
	}
	item := plainItem(field.Name, CompletionKindField)
	if value.Known() {
		item.Detail = field.Name + ": " + describeValue(value)
		item.LabelDetails = labelDetails("", describeValue(value))
	}
	return item
}

// bindingItem builds the item of a local name. Its type is the one the
// binding is declared with, which a reassigned binding may no longer hold.
// A local that still holds a host or sandbox callable stands for that
// declaration, so it is offered only where the declaration is: an alias of
// a method an entry forbids is as forbidden as the method.
func (request *completionRequest) bindingItem(binding *Binding) (CompletionItem, bool) {
	value := unknownValue
	if !binding.Reassigned() {
		value = request.view.BindingValue(binding)
	}
	if callee := value.member; callee != nil && !request.offered(callee) {
		switch {
		case value.kind == ValueMethod, value.kind == ValueBuiltin,
			value.kind == ValueTyped && functionSignature(value.declared) != nil:
			return CompletionItem{}, false
		}
	}
	item := plainItem(binding.name, CompletionKindVariable)
	item.Detail = bindingHeadline(binding, value)
	switch {
	case value.kind == ValueFunction:
		item.Kind = CompletionKindFunction
		item.LabelDetails = labelDetails(bareParameterList(functionParameterNames(value.function, false)), "")
	case value.Known():
		item.LabelDetails = labelDetails("", describeValue(value))
	}
	return item, true
}

var reservedWords = [...]string{
	"and", "break", "do", "else", "elseif", "end", "false", "for", "function", "goto", "if", "in",
	"local", "nil", "not", "or", "repeat", "return", "then", "true", "until", "while",
}

// completionKeywords returns the reserved words in name order. "global" is
// one only when the profile reserves it.
func completionKeywords(reservedGlobal bool) []string {
	keywords := slices.Clone(reservedWords[:])
	if reservedGlobal {
		position, _ := slices.BinarySearch(keywords, "global")
		keywords = slices.Insert(keywords, position, "global")
	}
	return keywords
}
