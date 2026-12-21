package analysis

import "strings"

// SymbolKind is the kind of a document symbol. The values are the
// protocol's.
type SymbolKind int

const (
	// SymbolKindMethod is a function declared with a colon.
	SymbolKindMethod SymbolKind = 6
	// SymbolKindFunction is any other function.
	SymbolKindFunction SymbolKind = 12
)

// DocumentSymbol is one entry of a document's outline. It encodes as the
// protocol's DocumentSymbol.
type DocumentSymbol struct {
	// Name is the name the function is defined under, such as
	// "npc.on_notice", "helper" or `hooks["on_notice"]`.
	Name string `json:"name"`
	// Detail is the parameter list, such as "(ctx, option)". For a function
	// bound to profile entries it starts with "entry" and their names, such
	// as "entry on_notice (ctx)".
	Detail string     `json:"detail,omitempty"`
	Kind   SymbolKind `json:"kind"`
	// Range covers the whole definition, including the name it is stored
	// under.
	Range Range `json:"range"`
	// SelectionRange is the last name of the definition and lies inside
	// Range. For a string key it is the text between the quotes.
	SelectionRange Range `json:"selectionRange"`
	// Children are the named functions defined inside this one.
	Children []DocumentSymbol `json:"children,omitempty"`

	// Entries are the profile entries the function is bound to, in sorted
	// order.
	Entries []string `json:"-"`
}

// DocumentSymbols returns the outline of the document: every function that
// is defined under a name, in source order, with the named functions it
// contains as children. That covers functions bound to profile entries,
// local functions, functions stored in tables and functions assigned to a
// name. A plain string literal key names a function as an identifier does,
// in `hooks["on_notice"] = function() end` and in a table constructor; any
// other key is computed and names nothing. An anonymous function is left
// out and the named functions inside it belong to the nearest named
// function around it. The chunk itself is not listed.
//
// Incomplete source is outlined as far as it was recovered: a function
// without its "end" reaches as far as the tolerant parser took its body,
// and a function whose name is absent is left out. The result is never
// nil, so it encodes as an array, and depends only on the view.
func (view *SemanticView) DocumentSymbols() []DocumentSymbol {
	type outline struct {
		symbol   DocumentSymbol
		children []*outline
	}
	root := &outline{}
	owners := map[*Function]*outline{view.functions[0]: root}
	for _, function := range view.functions[1:] {
		owner := owners[function.parent]
		displayName, selection, kind := function.name, Span{}, SymbolKindFunction
		span := function.node.span
		if name := functionNameNode(function); name != nil {
			selection = identifierSpan(name)
			if name.role == RoleMethod {
				kind = SymbolKindMethod
			}
			if target := literalTarget(function.node); function.node.kind == NodeFunctionExpression && target != nil {
				span.Start = min(span.Start, target.span.Start)
				span.End = max(span.End, target.span.End)
			}
		} else if stored, key, keyName := stringKeyTarget(function.node); key != nil {
			// The key was accepted without escapes, so its name is the
			// text between its quotes.
			selection = Span{Start: key.span.Start + 1, End: key.span.End - 1}
			span.Start = min(span.Start, stored.span.Start)
			span.End = max(span.End, stored.span.End)
			if displayName == "" {
				displayName = keyName
			}
		}
		if selection == (Span{}) || displayName == "" {
			owners[function] = owner
			continue
		}
		detail := namedCallable("", functionParameterNames(function, false)).label
		if len(function.entries) > 0 {
			detail = "entry " + strings.Join(function.entries, ", ") + " " + detail
		}
		listed := &outline{symbol: DocumentSymbol{
			Name:           displayName,
			Detail:         detail,
			Kind:           kind,
			Range:          view.rangeOf(span),
			SelectionRange: view.rangeOf(selection),
			Entries:        function.Entries(),
		}}
		owner.children = append(owner.children, listed)
		owners[function] = listed
	}
	// Functions nest only as deep as blocks do, which the snapshot's depth
	// limit bounds, so this recursion is bounded too.
	var build func(listed []*outline) []DocumentSymbol
	build = func(listed []*outline) []DocumentSymbol {
		symbols := make([]DocumentSymbol, len(listed))
		for index, child := range listed {
			symbols[index] = child.symbol
			if len(child.children) > 0 {
				symbols[index].Children = build(child.children)
			}
		}
		return symbols
	}
	return build(root.children)
}

// stringKeyTarget returns the plain string literal key a function
// expression is directly stored under, the node that stores it and the name
// the key spells: the index expression of `hooks["name"] = function() end`
// or the field of `{ ["name"] = function() end }`. The key is nil for any
// other function and for a computed key.
func stringKeyTarget(literal *Node) (stored, key *Node, name string) {
	if literal.kind != NodeFunctionExpression {
		return nil, nil, ""
	}
	if target := literalTarget(literal); target != nil {
		if target.kind == NodeIndexExpression {
			stored = target
		}
	} else if parent := literal.parent; parent != nil && parent.kind == NodeTableField && literal.role == RoleValue {
		stored = parent
	}
	if stored == nil {
		return nil, nil, ""
	}
	key = presentChild(stored, RoleKey)
	if key == nil {
		return nil, nil, ""
	}
	name, ok := stringKeyName(key)
	if !ok {
		return nil, nil, ""
	}
	return stored, key, name
}
