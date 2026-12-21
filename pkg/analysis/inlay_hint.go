package analysis

import "sort"

// InlayHintKind is the kind of an inlay hint. The values are the
// protocol's.
type InlayHintKind int

// InlayHintParameter marks a hint that names a parameter.
const InlayHintParameter InlayHintKind = 2

// InlayHint is a label an editor shows inside the text without it being
// part of the text. It encodes as the protocol's InlayHint.
type InlayHint struct {
	// Position is where the label is shown: the start of the argument.
	Position Position `json:"position"`
	// Label is the parameter name followed by a colon, such as "count:".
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
		call, resolved := view.CallOf(node)
		if list == nil || !resolved {
			continue
		}
		names, shift := view.argumentNames(call)
		position := -1
		for argument := range list.ChildrenWithRole(RoleArgument) {
			position++
			index := position + shift
			if index < 0 || index >= len(names) || argument.Missing() || !span.Contains(argument.span.Start) {
				continue
			}
			name := names[index]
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
	return hints, nil
}

// argumentNames returns the parameter names of the declaration a call
// invokes, and the shift from the index of a written argument to its
// parameter. A negative index is a receiver written as an argument.
func (view *SemanticView) argumentNames(call Call) (names []string, shift int) {
	switch {
	case call.Signature != nil:
		names = make([]string, len(call.Signature.Params))
		for index, parameter := range call.Signature.Params {
			names[index] = parameter.Name
		}
		return names, call.ParameterOffset
	case call.Member != nil && call.Member.kind == MemberBuiltin:
		callable, isFunction := builtinCallable(call.Member)
		if !isFunction {
			return nil, 0
		}
		for _, parameter := range callable.parameters {
			names = append(names, callable.label[parameter.Start:parameter.End])
		}
		if call.Method {
			shift = 1
		}
		return names, shift
	case call.Function != nil:
		switch implicitSelf := declaresImplicitSelf(call.Function); {
		case implicitSelf && !call.Method:
			shift = -1
		case !implicitSelf && call.Method:
			shift = 1
		}
		return functionParameterNames(call.Function, false), shift
	}
	return nil, 0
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
