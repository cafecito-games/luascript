package analysis

import (
	"errors"
	"fmt"
	"slices"
)

// ErrUnknownSymbolSet reports a symbol set the profile does not declare.
var ErrUnknownSymbolSet = errors.New("unknown symbol set")

// Location is a range of a document. It encodes as the protocol's Location.
type Location struct {
	// URI is the document's URI as the caller supplied it. The analysis
	// never reads it.
	URI   string `json:"uri"`
	Range Range  `json:"range"`
}

// DocumentHighlightKind says how a highlighted occurrence uses its name.
// The values are the protocol's.
type DocumentHighlightKind int

const (
	// HighlightRead is an occurrence that reads the name.
	HighlightRead DocumentHighlightKind = 2
	// HighlightWrite is the declaration of a local and every assignment to
	// it.
	HighlightWrite DocumentHighlightKind = 3
)

// DocumentHighlight is one occurrence of the name at a cursor. It encodes
// as the protocol's DocumentHighlight.
type DocumentHighlight struct {
	Range Range                 `json:"range"`
	Kind  DocumentHighlightKind `json:"kind"`
}

// ReferenceOptions carries the parameters of a reference query.
type ReferenceOptions struct {
	// URI is the URI the locations name the document by.
	URI string
	// IncludeDeclaration lists the declaring name of a local with its
	// references.
	IncludeDeclaration bool
}

// occurrence is one place a name is written.
type occurrence struct {
	span Span
	// declaration marks the name that declares a local.
	declaration bool
	// write marks a declaration or an assignment target.
	write bool
}

// identifierAt returns the identifier a cursor at offset touches: the one
// it is inside or at the start of, otherwise the one it is directly after.
// A cursor inside a comment touches none.
func (view *SemanticView) identifierAt(offset int) (*Node, bool) {
	return view.nameAt(offset, false)
}

// nameAt also allows a string token's owner when includeStrings is true
// and the cursor is past the opening delimiter.
func (view *SemanticView) nameAt(offset int, includeStrings bool) (*Node, bool) {
	snapshot := view.snapshot
	if _, inside := snapshot.CommentAt(offset); inside {
		return nil, false
	}
	index, found := snapshot.TokenAt(offset)
	if found {
		token := snapshot.tokens[index]
		if token.kind == TokenIdentifier || includeStrings && token.kind == TokenString && offset > token.span.Start {
			return view.tokenOwner(index), true
		}
	}
	index, found = snapshot.TokenEndingAt(offset)
	if !found || snapshot.tokens[index].kind != TokenIdentifier {
		return nil, false
	}
	return view.tokenOwner(index), true
}

// bindingOfName returns the local a name node declares or refers to, or
// nil for any other node.
func (view *SemanticView) bindingOfName(name *Node) *Binding {
	switch name.kind {
	case NodeNameExpression:
		return view.references[name]
	case NodeName:
		return view.bindingByNode[name]
	}
	return nil
}

// symbolIdentity is a name read from a symbol set, declared or not.
type symbolIdentity struct {
	set  string
	name string
}

// symbolAccess returns the symbol a member access names and the span of the
// name as written: the identifier of "items.pelt" and the text between the
// quotes of `items["pelt"]`. The receiver must be known to be a symbol set,
// through any alias, and the name is whatever the script wrote, so a name
// the set does not declare is identified too.
func (view *SemanticView) symbolAccess(access *Node) (symbolIdentity, Span, bool) {
	record, ok := view.accesses[access]
	if !ok || record.nameNode == nil || record.nameNode.Missing() {
		return symbolIdentity{}, Span{}, false
	}
	if record.status != MemberResolved && record.status != MemberNotFound {
		return symbolIdentity{}, Span{}, false
	}
	set, isSet := receiverSet(record.receiver)
	if !isSet {
		return symbolIdentity{}, Span{}, false
	}
	span := record.nameNode.span
	if record.nameNode.kind != NodeName {
		// A string key was accepted without escapes, so the name is the
		// text between its quotes.
		span = Span{Start: span.Start + 1, End: span.End - 1}
	}
	return symbolIdentity{set: set, name: record.name}, span, true
}

// symbolOfName returns the symbol a name or plain string key identifies
// when the cursor touches its name span, including its end.
func (view *SemanticView) symbolOfName(name *Node, offset int) (symbolIdentity, Span, bool) {
	memberName := name.kind == NodeName && name.role == RoleName
	stringKey := name.kind == NodeStringExpression && name.role == RoleKey
	if name.parent == nil || !memberName && !stringKey {
		return symbolIdentity{}, Span{}, false
	}
	identity, span, ok := view.symbolAccess(name.parent)
	if !ok || offset < span.Start || offset > span.End {
		return symbolIdentity{}, Span{}, false
	}
	return identity, span, true
}

// bindingOccurrences lists the declaration and every reference of a local,
// in source order.
func bindingOccurrences(binding *Binding) []occurrence {
	occurrences := make([]occurrence, 0, len(binding.references)+1)
	if binding.declaration != nil {
		occurrences = append(occurrences, occurrence{span: identifierSpan(binding.declaration), declaration: true, write: true})
	}
	for _, reference := range binding.references {
		occurrences = append(occurrences, occurrence{span: reference.span, write: assigns(reference)})
	}
	slices.SortFunc(occurrences, func(left, right occurrence) int { return left.span.Start - right.span.Start })
	return occurrences
}

// assigns reports whether a name expression is written to where it stands:
// as an assignment target or as the name of a function statement.
func assigns(name *Node) bool {
	parent := name.parent
	if parent == nil || name.role != RoleTarget {
		return false
	}
	switch parent.kind {
	case NodeAssignmentStatement:
		return true
	case NodeFunctionStatement:
		return parent.ChildWithRole(RoleMethod) == nil
	}
	return false
}

// symbolOccurrences lists every access of one symbol, in source order.
// Member accesses are found in the order the tree lists them, which is
// source order of the access and not always of the name, so the result is
// sorted.
func (view *SemanticView) symbolOccurrences(identity symbolIdentity) []occurrence {
	occurrences := []occurrence{}
	for node := range view.snapshot.root.Walk() {
		switch node.kind {
		case NodeMemberExpression, NodeIndexExpression, NodeMethodCallExpression:
		default:
			continue
		}
		if found, span, ok := view.symbolAccess(node); ok && found == identity {
			occurrences = append(occurrences, occurrence{span: span})
		}
	}
	slices.SortFunc(occurrences, func(left, right occurrence) int { return left.span.Start - right.span.Start })
	return occurrences
}

// occurrencesAt lists the occurrences of the local, upvalue or symbol at
// the cursor. It returns nil for anything else.
func (view *SemanticView) occurrencesAt(offset int) []occurrence {
	name, found := view.nameAt(offset, true)
	if !found {
		return nil
	}
	if binding := view.bindingOfName(name); binding != nil {
		return bindingOccurrences(binding)
	}
	if identity, _, ok := view.symbolOfName(name, offset); ok {
		return view.symbolOccurrences(identity)
	}
	return nil
}

// Definition returns the declaring name of a local or upvalue, or the name
// of the unique definition that reaches a document table field or method.
// The cursor can touch an identifier or either edge of the name in a plain
// quoted key. The returned range covers the name alone.
//
// It returns nil, which encodes as null, when the document cannot prove a
// definition. This includes host declarations and fields of escaped tables.
// uri is the URI the location names the document by.
//
// It fails for an offset outside the source or inside a UTF-8 sequence. The
// result depends only on the view and the arguments.
func (view *SemanticView) Definition(offset int, uri string) (*Location, error) {
	if err := view.checkCursor(offset); err != nil {
		return nil, err
	}
	name, found := view.nameAt(offset, true)
	if !found {
		return nil, nil
	}
	if binding := view.bindingOfName(name); binding != nil && binding.declaration != nil {
		return &Location{URI: uri, Range: view.rangeOf(identifierSpan(binding.declaration))}, nil
	}
	if span, ok := view.fieldDefinitionSpan(name, offset); ok {
		return &Location{URI: uri, Range: view.rangeOf(span)}, nil
	}
	return nil, nil
}

func (view *SemanticView) fieldDefinitionSpan(name *Node, offset int) (Span, bool) {
	access := name.parent
	record, ok := view.accesses[access]
	if !ok || record.nameNode != name || record.receiver.kind != ValueTable {
		return Span{}, false
	}
	span := fieldNameSpan(name)
	if offset < span.Start || offset > span.End {
		return Span{}, false
	}

	table := record.receiver.table
	field := table.fields[record.name]
	if field == nil || !table.settled(field) {
		return Span{}, false
	}
	definition := field.definitions[0]
	target := definitionNameNode(definition)
	if target == nil {
		target = presentChild(definition, RoleKey)
		if target == nil {
			return Span{}, false
		}
		if _, ok := stringKeyName(target); !ok {
			return Span{}, false
		}
	}

	// For a read, the definition must already have taken effect. A write
	// can identify its own name as soon as the cursor touches it.
	if target != name && !field.definedAt(view.scopeAt(access.span.Start).function, access.span.Start) {
		return Span{}, false
	}
	return fieldNameSpan(target), true
}

// fieldNameSpan covers the name alone, excluding a plain key's quotes.
func fieldNameSpan(name *Node) Span {
	if name.kind == NodeName {
		return identifierSpan(name)
	}
	return Span{Start: name.span.Start + 1, End: name.span.End - 1}
}

// References returns every place the document uses the local, upvalue or
// symbol at a cursor, in source order.
//
// For a local or an upvalue those are the name expressions bound to that
// one declaration, so a shadowing local of the same spelling, a field, a
// string and a comment are never listed. The declaring name is listed only
// with IncludeDeclaration. For a symbol read from a symbol set they are the
// accesses SymbolReferences lists for that set and name. The cursor can be
// on an identifier or within the name span of a plain quoted key, including
// its end. Anything else has no references the analysis can prove, and the
// result is empty.
//
// The result is never nil, so it encodes as an array. It fails for an
// offset outside the source or inside a UTF-8 sequence, and depends only
// on the view and the arguments.
func (view *SemanticView) References(offset int, options ReferenceOptions) ([]Location, error) {
	if err := view.checkCursor(offset); err != nil {
		return nil, err
	}
	locations := []Location{}
	for _, found := range view.occurrencesAt(offset) {
		if found.declaration && !options.IncludeDeclaration {
			continue
		}
		locations = append(locations, Location{URI: options.URI, Range: view.rangeOf(found.span)})
	}
	return locations, nil
}

// DocumentHighlights returns the occurrences References lists for
// the cursor, always with the declaration, each marked as a
// read or a write. The declaration of a local and every assignment to it
// are writes.
//
// The result is never nil, so it encodes as an array. It fails for an
// offset outside the source or inside a UTF-8 sequence, and depends only
// on the view and the offset.
func (view *SemanticView) DocumentHighlights(offset int) ([]DocumentHighlight, error) {
	if err := view.checkCursor(offset); err != nil {
		return nil, err
	}
	highlights := []DocumentHighlight{}
	for _, found := range view.occurrencesAt(offset) {
		kind := HighlightRead
		if found.write {
			kind = HighlightWrite
		}
		highlights = append(highlights, DocumentHighlight{Range: view.rangeOf(found.span), Kind: kind})
	}
	return highlights, nil
}

// SymbolReferences returns every place the document reads name from the
// symbol set, in source order: "items.pelt", `items["pelt"]` with a plain
// string literal, and the same through a local alias of the set. Each
// range covers the name alone, without the quotes of a string key.
//
// A reference is identified by the set its receiver is declared as and by
// the name as written. The same spelling read from another set, from a
// table of the document or from a receiver the analysis does not know is
// not a reference, and neither is a string or a comment. The name need not
// be declared: the uses of a label the context no longer lists are found
// too.
//
// uri is the URI the locations name the document by. The result is never
// nil, so it encodes as an array. It fails with ErrUnknownSymbolSet for a
// set the profile does not declare and with ErrInvalidQueryOptions for an
// empty name, and depends only on the view and the arguments.
func (view *SemanticView) SymbolReferences(uri, set, name string) ([]Location, error) {
	if _, declared := view.members.profile.SymbolSets[set]; !declared {
		return nil, fmt.Errorf("%w: %q", ErrUnknownSymbolSet, set)
	}
	if name == "" {
		return nil, fmt.Errorf("%w: the symbol name is empty", ErrInvalidQueryOptions)
	}
	locations := []Location{}
	for _, found := range view.symbolOccurrences(symbolIdentity{set: set, name: name}) {
		locations = append(locations, Location{URI: uri, Range: view.rangeOf(found.span)})
	}
	return locations, nil
}
