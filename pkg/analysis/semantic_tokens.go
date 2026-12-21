package analysis

import (
	"slices"
	"sort"
)

// SemanticTokenType is one entry of the token type legend. The value is
// the name a client reads in the legend.
type SemanticTokenType string

// The token types of the legend. The first eleven are standard protocol
// types and the last five are LuaScript's own.
const (
	// SemanticTokenComment is a comment.
	SemanticTokenComment SemanticTokenType = "comment"
	// SemanticTokenKeyword is a reserved word, including nil, true, false
	// and the word operators.
	SemanticTokenKeyword SemanticTokenType = "keyword"
	// SemanticTokenString is a string literal.
	SemanticTokenString SemanticTokenType = "string"
	// SemanticTokenNumber is a numeric literal.
	SemanticTokenNumber SemanticTokenType = "number"
	// SemanticTokenOperator is a symbolic operator, including "=".
	SemanticTokenOperator SemanticTokenType = "operator"
	// SemanticTokenVariable is a local, a loop variable or a global the
	// document assigns.
	SemanticTokenVariable SemanticTokenType = "variable"
	// SemanticTokenParameter is a function parameter, including self.
	SemanticTokenParameter SemanticTokenType = "parameter"
	// SemanticTokenFunction is a function: a local or global function of
	// the document, a function stored in a document table or a sandbox
	// function.
	SemanticTokenFunction SemanticTokenType = "function"
	// SemanticTokenMethod is a function declared or called with a colon
	// that no host declaration describes.
	SemanticTokenMethod SemanticTokenType = "method"
	// SemanticTokenProperty is a field of a document table, a sandbox
	// constant or a member the analysis could not resolve.
	SemanticTokenProperty SemanticTokenType = "property"
	// SemanticTokenNamespace is a sandbox library such as math.
	SemanticTokenNamespace SemanticTokenType = "namespace"
	// SemanticTokenEntryFunction is the name a function bound to a profile
	// entry is defined under.
	SemanticTokenEntryFunction SemanticTokenType = "entryFunction"
	// SemanticTokenHostMember is a declaration of the host: a global, a
	// field, a method or a document context field.
	SemanticTokenHostMember SemanticTokenType = "hostMember"
	// SemanticTokenSymbolSet is a host global that is a symbol set.
	SemanticTokenSymbolSet SemanticTokenType = "symbolSet"
	// SemanticTokenSymbol is a declared member of a symbol set.
	SemanticTokenSymbol SemanticTokenType = "symbol"
	// SemanticTokenUnknownSymbol is a name read from a symbol set that the
	// set does not declare.
	SemanticTokenUnknownSymbol SemanticTokenType = "unknownSymbol"
)

// SemanticTokenModifiers is a set of token modifiers. Bit i stands for
// entry i of the modifier legend.
type SemanticTokenModifiers uint32

const (
	// SemanticModifierDeclaration marks the name that declares a local, a
	// parameter, a function or a table field.
	SemanticModifierDeclaration SemanticTokenModifiers = 1 << iota
	// SemanticModifierReadonly marks a local declared <const> or <close>.
	SemanticModifierReadonly
	// SemanticModifierDefaultLibrary marks a sandbox builtin.
	SemanticModifierDefaultLibrary
)

// The legend is the wire format of every semantic token, so both lists only
// ever grow at the end.
var (
	semanticTokenTypes = []SemanticTokenType{
		SemanticTokenComment, SemanticTokenKeyword, SemanticTokenString, SemanticTokenNumber,
		SemanticTokenOperator, SemanticTokenVariable, SemanticTokenParameter, SemanticTokenFunction,
		SemanticTokenMethod, SemanticTokenProperty, SemanticTokenNamespace,
		SemanticTokenEntryFunction, SemanticTokenHostMember, SemanticTokenSymbolSet,
		SemanticTokenSymbol, SemanticTokenUnknownSymbol,
	}
	semanticTokenModifiers = []string{"declaration", "readonly", "defaultLibrary"}
	semanticTokenTypeIndex = func() map[SemanticTokenType]uint32 {
		indexes := make(map[SemanticTokenType]uint32, len(semanticTokenTypes))
		for index, name := range semanticTokenTypes {
			indexes[name] = uint32(index)
		}
		return indexes
	}()
)

// SemanticTokensLegend names the token types and modifiers the numbers of a
// SemanticTokens result stand for. It encodes as the protocol's
// SemanticTokensLegend.
type SemanticTokensLegend struct {
	TokenTypes     []SemanticTokenType `json:"tokenTypes"`
	TokenModifiers []string            `json:"tokenModifiers"`
}

// SemanticTokenLegend returns the legend of every SemanticTokens result.
// It is stable: an entry never moves or changes meaning, and a later
// release only appends. The token types are, in order, comment, keyword,
// string, number, operator, variable, parameter, function, method, property,
// namespace, entryFunction, hostMember, symbolSet, symbol and unknownSymbol.
// The modifiers are declaration, readonly and defaultLibrary.
func SemanticTokenLegend() SemanticTokensLegend {
	return SemanticTokensLegend{
		TokenTypes:     slices.Clone(semanticTokenTypes),
		TokenModifiers: slices.Clone(semanticTokenModifiers),
	}
}

// ClassifiedToken is one classified stretch of source.
type ClassifiedToken struct {
	// Span is the token or comment in the view's source. It can cover
	// several lines for a long string or a long comment.
	Span      Span
	Type      SemanticTokenType
	Modifiers SemanticTokenModifiers
}

// SemanticTokens is the classification of a whole document in the
// protocol's relative encoding. It encodes as the protocol's SemanticTokens.
type SemanticTokens struct {
	// Data holds five numbers per token: the line relative to the previous
	// token, the start character relative to the previous token on the
	// same line or to the line start, the length, the index of the type in
	// the legend and the modifier bits. Characters and lengths count UTF-16
	// code units.
	Data []uint32 `json:"data"`
}

// operatorTexts are the punctuation tokens classified as operators. The
// angle brackets of an attribute are excluded where they are classified.
var operatorTexts = map[string]bool{
	"+": true, "-": true, "*": true, "/": true, "//": true, "%": true, "^": true, "#": true,
	"&": true, "~": true, "|": true, "<<": true, ">>": true, "..": true,
	"==": true, "~=": true, "<=": true, ">=": true, "<": true, ">": true, "=": true,
}

// ClassifyTokens classifies every comment and every token the analysis can
// name, ordered by position and never overlapping.
//
// Comments, keywords, strings, numbers and operators are classified from
// the token alone, so they are present in incomplete source too. An
// identifier is classified by what the view resolved it to and is left out
// when the view resolved nothing: an unknown or excluded global, an
// attribute, a label, and any name inside text the tolerant parser could
// not place. A member name the analysis could not resolve is a property,
// or a method when it is called with a colon.
//
// The result depends only on the view.
func (view *SemanticView) ClassifyTokens() []ClassifiedToken {
	snapshot := view.snapshot
	classifier := view.newTokenClassifier()
	classified := make([]ClassifiedToken, 0, snapshot.significantCount+len(snapshot.comments))
	comments := snapshot.comments
	for index := 0; index < snapshot.significantCount; index++ {
		lexical := snapshot.tokens[index]
		for len(comments) > 0 && comments[0].Span.Start < lexical.span.Start {
			classified = append(classified, ClassifiedToken{Span: comments[0].Span, Type: SemanticTokenComment})
			comments = comments[1:]
		}
		if tokenType, modifiers, ok := classifier.classify(index); ok {
			classified = append(classified, ClassifiedToken{Span: lexical.span, Type: tokenType, Modifiers: modifiers})
		}
	}
	for _, comment := range comments {
		classified = append(classified, ClassifiedToken{Span: comment.Span, Type: SemanticTokenComment})
	}
	return classified
}

// SemanticTokens returns the classification of ClassifyTokens in the
// protocol's relative encoding against SemanticTokenLegend. A token that
// covers several lines is sent as one token per line, without the line
// terminators, so the result suits a client with or without multiline
// token support.
func (view *SemanticView) SemanticTokens() *SemanticTokens {
	sourceMap := view.snapshot.sourceMap
	classified := view.ClassifyTokens()
	data := make([]uint32, 0, 5*len(classified))
	previousLine, previousCharacter := 0, 0
	for _, token := range classified {
		line := sort.Search(len(sourceMap.protocolLineStarts), func(candidate int) bool {
			return sourceMap.protocolLineStarts[candidate] > token.Span.Start
		}) - 1
		for ; line < len(sourceMap.protocolLineStarts) && sourceMap.protocolLineStarts[line] < token.Span.End; line++ {
			content := lineContent(sourceMap.source, sourceMap.protocolLineStarts, line)
			start := max(token.Span.Start, content.start)
			end := min(token.Span.End, content.start+len(content.text))
			if end <= start {
				continue
			}
			character := utf16Length(sourceMap.source[content.start:start])
			deltaCharacter := character
			if line == previousLine {
				deltaCharacter -= previousCharacter
			}
			data = append(data,
				uint32(line-previousLine), uint32(deltaCharacter), uint32(utf16Length(sourceMap.source[start:end])),
				semanticTokenTypeIndex[token.Type], uint32(token.Modifiers))
			previousLine, previousCharacter = line, character
		}
	}
	return &SemanticTokens{Data: data}
}

// tokenClassifier holds what classifying identifiers needs beyond the view:
// the names functions are defined under.
type tokenClassifier struct {
	view *SemanticView
	// functionNames maps the name node of each named function to it.
	functionNames map[*Node]*Function
	// entryNames holds the name nodes profile entries are defined under.
	entryNames map[*Node]bool
}

func (view *SemanticView) newTokenClassifier() *tokenClassifier {
	classifier := &tokenClassifier{
		view:          view,
		functionNames: make(map[*Node]*Function),
		entryNames:    make(map[*Node]bool),
	}
	for _, function := range view.functions {
		name := functionNameNode(function)
		if name == nil {
			continue
		}
		classifier.functionNames[name] = function
		if len(function.entries) > 0 {
			classifier.entryNames[name] = true
		}
	}
	for _, entry := range view.module.Entries {
		if entry.Function == nil {
			continue
		}
		for _, definition := range entry.Definitions {
			if name := definitionNameNode(definition); name != nil {
				classifier.entryNames[name] = true
			}
		}
	}
	return classifier
}

// functionNameNode returns the node holding the last name a function is
// defined under: the method or the last member of a function statement, the
// declared name of a local or global function, and for a function
// expression the table field, local or assignment target it is directly
// stored under. It returns nil for the chunk, for an anonymous function and
// where the source lacks the name, which includes a method whose name is
// still missing after its colon: the receiver before it is not the name.
func functionNameNode(function *Function) *Node {
	node := function.node
	switch node.kind {
	case NodeFunctionStatement:
		if method := node.ChildWithRole(RoleMethod); method != nil {
			if method.Missing() {
				return nil
			}
			return method
		}
		return lastName(presentChild(node, RoleTarget))
	case NodeLocalFunctionStatement, NodeGlobalFunctionStatement:
		return presentChild(node, RoleName)
	case NodeFunctionExpression:
		return lastName(literalTarget(node))
	}
	return nil
}

// lastName returns the identifier node an access path ends in: the node
// itself for a plain name and the member name of "object.name". It returns
// nil for anything else, including an index expression.
func lastName(target *Node) *Node {
	if target == nil {
		return nil
	}
	switch target.kind {
	case NodeName, NodeNameExpression:
		return target
	case NodeMemberExpression:
		return presentChild(target, RoleName)
	}
	return nil
}

// definitionNameNode returns the identifier node of the field name in a
// node that defines a table field, or nil when the field is not named by an
// identifier.
func definitionNameNode(definition *Node) *Node {
	named := definition
	if definition.kind == NodeFunctionStatement {
		if method := presentChild(definition, RoleMethod); method != nil {
			return method
		}
		if target := presentChild(definition, RoleTarget); target != nil {
			named = target
		}
	}
	if name := presentChild(named, RoleName); name != nil && name.kind == NodeName {
		return name
	}
	return nil
}

func (classifier *tokenClassifier) classify(index int) (SemanticTokenType, SemanticTokenModifiers, bool) {
	view := classifier.view
	lexical := view.snapshot.tokens[index]
	switch lexical.kind {
	case TokenKeyword:
		return SemanticTokenKeyword, 0, true
	case TokenString:
		return SemanticTokenString, 0, true
	case TokenNumber:
		return SemanticTokenNumber, 0, true
	case TokenPunctuation:
		text := view.snapshot.source[lexical.span.Start:lexical.span.End]
		if !operatorTexts[text] || view.tokenOwner(index).kind == NodeAttribute {
			return "", 0, false
		}
		return SemanticTokenOperator, 0, true
	case TokenIdentifier:
		owner := view.tokenOwner(index)
		switch owner.kind {
		case NodeGlobalStatement, NodeGlobalFunctionStatement, NodeGlobalWildcardStatement:
			// Where "global" is not reserved it is an identifier that
			// these statements still read as their keyword.
			return SemanticTokenKeyword, 0, true
		}
		return classifier.identifier(owner)
	}
	return "", 0, false
}

func (classifier *tokenClassifier) identifier(name *Node) (SemanticTokenType, SemanticTokenModifiers, bool) {
	view := classifier.view
	if classifier.entryNames[name] {
		return SemanticTokenEntryFunction, SemanticModifierDeclaration, true
	}
	switch name.kind {
	case NodeNameExpression:
		if function := classifier.functionNames[name]; function != nil {
			// "function helper() end" assigns the name it defines.
			tokenType, modifiers, ok := classifier.reference(name)
			if !ok || tokenType == SemanticTokenVariable {
				return SemanticTokenFunction, modifiers | SemanticModifierDeclaration, true
			}
			return tokenType, modifiers | SemanticModifierDeclaration, true
		}
		return classifier.reference(name)
	case NodeName:
	default:
		return "", 0, false
	}
	if binding := view.bindingByNode[name]; binding != nil {
		tokenType, modifiers := bindingTokenType(binding, binding.value)
		return tokenType, modifiers | SemanticModifierDeclaration, true
	}
	if function := classifier.functionNames[name]; function != nil {
		if name.role == RoleMethod {
			return SemanticTokenMethod, SemanticModifierDeclaration, true
		}
		return SemanticTokenFunction, SemanticModifierDeclaration, true
	}
	parent := name.parent
	switch {
	case name.role == RoleName && (parent.kind == NodeMemberExpression || parent.kind == NodeMethodCallExpression):
		return classifier.member(parent)
	case name.role == RoleName && parent.kind == NodeTableField:
		return SemanticTokenProperty, SemanticModifierDeclaration, true
	case name.role == RoleName && (parent.kind == NodeGlobalStatement || parent.kind == NodeGlobalFunctionStatement):
		return SemanticTokenVariable, SemanticModifierDeclaration, true
	}
	return "", 0, false
}

// bindingTokenType classifies a local name holding value.
func bindingTokenType(binding *Binding, value Value) (SemanticTokenType, SemanticTokenModifiers) {
	var modifiers SemanticTokenModifiers
	if binding.attribute != "" {
		modifiers |= SemanticModifierReadonly
	}
	switch binding.kind {
	case BindingParameter, BindingImplicitSelf, BindingVarargParameter:
		return SemanticTokenParameter, modifiers
	case BindingLocalFunction:
		return SemanticTokenFunction, modifiers
	}
	if value.kind == ValueFunction {
		return SemanticTokenFunction, modifiers
	}
	return SemanticTokenVariable, modifiers
}

func (classifier *tokenClassifier) reference(name *Node) (SemanticTokenType, SemanticTokenModifiers, bool) {
	view := classifier.view
	reference, ok := view.ReferenceOf(name)
	if !ok {
		return "", 0, false
	}
	switch reference.Kind {
	case ReferenceLocal, ReferenceUpvalue:
		tokenType, modifiers := bindingTokenType(reference.Binding, reference.Value)
		return tokenType, modifiers, true
	case ReferenceHostGlobal:
		if reference.Member.declared.Kind() == TypeKindSet {
			return SemanticTokenSymbolSet, 0, true
		}
		return SemanticTokenHostMember, 0, true
	case ReferenceBuiltin:
		return view.builtinTokenType(reference.Member, false), SemanticModifierDefaultLibrary, true
	case ReferenceScriptGlobal:
		return SemanticTokenVariable, 0, true
	}
	return "", 0, false
}

func (view *SemanticView) builtinTokenType(member *Member, method bool) SemanticTokenType {
	switch view.members.catalog.entries[member.path].Kind {
	case CatalogLibrary, CatalogEnvironment:
		return SemanticTokenNamespace
	case CatalogFunction:
		if method {
			return SemanticTokenMethod
		}
		return SemanticTokenFunction
	}
	return SemanticTokenProperty
}

// member classifies the name of "object.name" or "object:name(...)".
func (classifier *tokenClassifier) member(access *Node) (SemanticTokenType, SemanticTokenModifiers, bool) {
	view := classifier.view
	method := access.kind == NodeMethodCallExpression
	unresolved := SemanticTokenProperty
	if method {
		unresolved = SemanticTokenMethod
	}
	record, ok := view.accesses[access]
	if !ok {
		return unresolved, 0, true
	}
	switch record.status {
	case MemberResolved:
	case MemberNotFound:
		if _, isSet := receiverSet(record.receiver); isSet {
			return SemanticTokenUnknownSymbol, 0, true
		}
		return unresolved, 0, true
	case MemberExcluded:
		return "", 0, false
	default:
		return unresolved, 0, true
	}
	switch record.member.kind {
	case MemberSymbol:
		return SemanticTokenSymbol, 0, true
	case MemberGlobal:
		if record.member.declared.Kind() == TypeKindSet {
			return SemanticTokenSymbolSet, 0, true
		}
		return SemanticTokenHostMember, 0, true
	case MemberField, MemberMethod, MemberContextField:
		return SemanticTokenHostMember, 0, true
	case MemberBuiltin:
		return view.builtinTokenType(record.member, method), SemanticModifierDefaultLibrary, true
	}
	if resolved, _ := view.MemberOf(access); resolved.Value.kind == ValueFunction {
		if method {
			return SemanticTokenMethod, 0, true
		}
		return SemanticTokenFunction, 0, true
	}
	return unresolved, 0, true
}

// receiverSet returns the symbol set a value is the namespace of.
func receiverSet(receiver Value) (string, bool) {
	if receiver.kind != ValueTyped {
		return "", false
	}
	declared := receiver.declared
	if declared.Optional != nil {
		declared = *declared.Optional
	}
	if declared.Kind() != TypeKindSet {
		return "", false
	}
	return declared.Set, true
}
