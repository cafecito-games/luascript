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
	// "npc.on_notice" or "helper".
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
	// Range.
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
// name. An anonymous function is left out and the named functions inside
// it belong to the nearest named function around it. The chunk itself is
// not listed.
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
		name := functionNameNode(function)
		if name == nil || function.name == "" {
			owners[function] = owner
			continue
		}
		span := function.node.span
		if target := literalTarget(function.node); function.node.kind == NodeFunctionExpression && target != nil {
			span.Start = min(span.Start, target.span.Start)
			span.End = max(span.End, target.span.End)
		}
		kind := SymbolKindFunction
		if name.role == RoleMethod {
			kind = SymbolKindMethod
		}
		detail := namedCallable("", functionParameterNames(function, false)).label
		if len(function.entries) > 0 {
			detail = "entry " + strings.Join(function.entries, ", ") + " " + detail
		}
		listed := &outline{symbol: DocumentSymbol{
			Name:           function.name,
			Detail:         detail,
			Kind:           kind,
			Range:          view.rangeOf(span),
			SelectionRange: view.rangeOf(identifierSpan(name)),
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
