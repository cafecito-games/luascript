package analysis

import (
	"cmp"
	"slices"
	"sort"
)

// InlayHintKind is the kind of an inlay hint. The values are the
// protocol's.
type InlayHintKind int

const (
	// InlayHintType marks a hint that gives a local's type.
	InlayHintType InlayHintKind = 1
	// InlayHintParameter marks a hint that names a parameter.
	InlayHintParameter InlayHintKind = 2
)

// InlayHintOptions configures which hints accompany parameter name hints.
type InlayHintOptions struct {
	// TypeHints includes the inferred host object types of stable locals.
	TypeHints bool
}

// InlayHint is a label an editor shows inside the text without it being
// part of the text. It encodes as the protocol's InlayHint.
type InlayHint struct {
	// Position marks the end of the local name or the start of the argument.
	Position Position `json:"position"`
	// Label is a type such as ": Bag" or a parameter name such as "count:".
	Label string        `json:"label"`
	Kind  InlayHintKind `json:"kind"`
	// PaddingRight asks for a space between the label and the argument.
	PaddingRight bool `json:"paddingRight"`
}

// InlayHints returns the parameter name of each call argument that starts
// inside the half-open span, as a hint in front of that argument.
//
// An argument is matched to a parameter the way Call.ParameterOffset
// says, so the receiver of a method never takes a name from the list:
// "bag:take(items.pelt, 1)" hints "item:" and "count:". A receiver that
// is written out as the first argument of a dot call gets no hint, and
// the rest of that call is named from the first declared parameter on.
// Names come from the declared signature of a host member or function
// value, from the catalog's declaration of a sandbox function, and from
// the parameter list of a function of the document.
//
// An argument gets no hint when its callee is unknown or declares no
// parameter at that position, when the parameter is a bare "...", when
// the argument is a variable or a member with the parameter's own name,
// as "count" and "bag.count" are for "count", and when the argument is
// absent. Of the arguments a named variadic parameter takes only the
// first is hinted.
//
// The result is ordered by position and never nil. It fails for a span
// outside the source, inside a UTF-8 sequence or ending before it starts.
// The result depends only on the view and the span.
func (view *SemanticView) InlayHints(span Span) ([]InlayHint, error) {
	return view.InlayHintsWithOptions(span, InlayHintOptions{})
}

// InlayHintsWithOptions returns the parameter name hints of InlayHints and,
// with TypeHints enabled, type hints after local names inside the half-open
// span. A local must have a named host object type, possibly optional, at
// its declaration and must never be reassigned. Hints appear in source
// order and the result is never nil on success.
func (view *SemanticView) InlayHintsWithOptions(span Span, options InlayHintOptions) ([]InlayHint, error) {
	if _, err := view.snapshot.sourceMap.SpanToRange(span); err != nil {
		return nil, err
	}
	type placed struct {
		offset int
		label  string
	}
	var found []placed
	for node := range view.snapshot.root.Walk() {
		if node.kind != NodeCallExpression && node.kind != NodeMethodCallExpression {
			continue
		}
		if node.span.End <= span.Start || node.span.Start >= span.End {
			continue
		}
		list := node.ChildWithRole(RoleArguments)
		call, resolved := view.calls[node]
		if list == nil || !resolved {
			continue
		}
		var builtin callableText
		if call.member != nil && call.member.kind == MemberBuiltin {
			builtin, _ = builtinCallable(call.member)
		}
		position := -1
		for argument := range list.ChildrenWithRole(RoleArgument) {
			position++
			if argument.Missing() || !span.Contains(argument.span.Start) {
				continue
			}
			name := call.argumentName(position, builtin)
			if name == "" || name == "..." || repeatsName(argument, name) {
				continue
			}
			found = append(found, placed{offset: argument.span.Start, label: name + ":"})
		}
	}
	sort.SliceStable(found, func(left, right int) bool { return found[left].offset < found[right].offset })
	hints := make([]InlayHint, len(found))
	for index, hint := range found {
		hints[index] = InlayHint{
			Position: view.rangeOf(Span{Start: hint.offset, End: hint.offset}).Start,
			Label:    hint.label, Kind: InlayHintParameter, PaddingRight: true,
		}
	}
	if options.TypeHints {
		hints = view.appendLocalTypeHints(hints, span)
	}
	return hints, nil
}

func (view *SemanticView) appendLocalTypeHints(hints []InlayHint, span Span) []InlayHint {
	parameterCount := len(hints)
	for _, binding := range view.bindings {
		name := binding.Declaration()
		if binding.Kind() != BindingLocal || name == nil || name.Missing() || binding.Reassigned() {
			continue
		}
		offset := identifierSpan(name).End
		if !span.Contains(offset) {
			continue
		}
		value := view.BindingValue(binding)
		if _, object := value.ObjectType(); !object {
			continue
		}
		declared, _ := value.Type()
		hints = append(hints, InlayHint{
			Position: view.rangeOf(Span{Start: offset, End: offset}).Start,
			Label:    ": " + declared.String(),
			Kind:     InlayHintType,
		})
	}
	if len(hints) > parameterCount {
		slices.SortStableFunc(hints, func(left, right InlayHint) int {
			if order := cmp.Compare(left.Position.Line, right.Position.Line); order != 0 {
				return order
			}
			return cmp.Compare(left.Position.Character, right.Position.Character)
		})
	}
	return hints
}

// argumentName reads one parameter directly from the resolved call. The
// public CallOf also copies the signature and results, which hints never
// need. Only a builtin needs a parameter list parsed from display text.
func (call *callRecord) argumentName(position int, builtin callableText) string {
	if call.signature != nil {
		index := position + call.parameterOffset
		if index >= 0 && index < len(call.signature.Params) {
			return call.signature.Params[index].Name
		}
		return ""
	}
	// Document functions and builtins include the receiver in their
	// parameter list, so a colon call consumes the first slot.
	if call.method {
		position++
	}
	if function := call.function; function != nil {
		if position == len(function.parameters) {
			return function.varargName
		}
		if position < len(function.parameters) && function.parameters[position].kind != BindingImplicitSelf {
			return function.parameters[position].name
		}
	} else if position < len(builtin.parameters) {
		span := builtin.parameters[position]
		return builtin.label[span.Start:span.End]
	}
	return ""
}

// repeatsName reports whether an argument already reads as the parameter
// name: a variable of that name, or a member access that ends in it.
func repeatsName(argument *Node, name string) bool {
	switch argument.kind {
	case NodeNameExpression:
		return argument.Text() == name
	case NodeMemberExpression:
		member := argument.ChildWithRole(RoleName)
		return member != nil && !member.Missing() && member.Text() == name
	}
	return false
}
