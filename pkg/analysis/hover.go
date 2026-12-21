package analysis

// HoverOptions carries what a client negotiated for hover.
type HoverOptions struct {
	// ContentFormat is the format of the hover text. Empty means
	// MarkupPlainText.
	ContentFormat MarkupKind
}

// Hover describes the name at a cursor. It encodes as a protocol Hover. A
// nil *Hover, which encodes as null, means the cursor is on nothing the
// analysis resolved.
type Hover struct {
	Contents MarkupContent `json:"contents"`
	// Range is the identifier or string literal described.
	Range Range `json:"range"`
}

// Hover describes the identifier a cursor at the byte offset touches: the
// one it is inside or at the start of, otherwise the one it is directly
// after. On a string with declared literal choices it shows the expected type.
//
// The text is, in this order and separated by blank lines: a code block,
// the declaration's summary, its documentation, the display detail a
// document gives a symbol or context field, and, for a declaration whose
// gate fails, the failed conditions with their active values. The code
// block of a host declaration holds its display signature, when it declares
// one, and always the signature derived from its types, such as
// `Bag:take(item: symbol("items"), count: integer) -> ()`. A sandbox
// builtin shows its annotations and declaration. A local shows the value it
// holds at that reference, and a function of the document its parameters
// and the typed signature of each entry it is bound to. In Markdown the
// code block is fenced as Lua and plain detail text is escaped. In plain
// text the same parts appear unadorned.
//
// It returns nil, without an error, when nothing is resolved there: a
// keyword, a literal without choices, a comment, an unknown name, an unknown member, an
// excluded builtin, or a field whose value the analysis does not know.
//
// It fails for an offset outside the source or inside a UTF-8 sequence and
// for invalid options. The result depends only on the view, the offset and
// the options.
func (view *SemanticView) Hover(offset int, options HoverOptions) (*Hover, error) {
	if err := view.checkCursor(offset); err != nil {
		return nil, err
	}
	format, err := resolveMarkupKind(options.ContentFormat)
	if err != nil {
		return nil, err
	}
	snapshot := view.snapshot
	if _, inside := snapshot.CommentAt(offset); inside {
		return nil, nil
	}
	index, found := snapshot.TokenAt(offset)
	if found && snapshot.Token(index).Kind == TokenString {
		expectation, choices := view.literalExpectation(index)
		if len(choices) > 0 || expectation.Type.Key != "" {
			described := description{code: []string{expectation.Type.String()}}
			if key := snapshot.tokens[index].decoded; key != nil && expectation.Type.Key != "" {
				if value, ok := view.context.keyType(expectation.Type.Key, *key); ok {
					described.code = append(described.code, LiteralType(*key).String()+": "+value.String())
				}
			}
			return &Hover{Contents: described.render(format), Range: view.rangeOf(snapshot.Token(index).Span)}, nil
		}
	}
	if !found || snapshot.Token(index).Kind != TokenIdentifier {
		index, found = snapshot.TokenEndingAt(offset)
	}
	if !found || snapshot.Token(index).Kind != TokenIdentifier {
		return nil, nil
	}
	described, ok := view.describeName(view.tokenOwner(index))
	if !ok {
		return nil, nil
	}
	return &Hover{
		Contents: described.render(format),
		Range:    view.rangeOf(snapshot.Token(index).Span),
	}, nil
}

// describeName describes what the node of an identifier token names.
func (view *SemanticView) describeName(name *Node) (description, bool) {
	switch name.kind {
	case NodeNameExpression:
		reference, _ := view.ReferenceOf(name)
		switch reference.Kind {
		case ReferenceLocal, ReferenceUpvalue:
			return view.describeBinding(reference.Binding, reference.Value), true
		case ReferenceHostGlobal, ReferenceBuiltin:
			return view.describeMember(reference.Member), true
		}
		return description{}, false
	case NodeName:
	default:
		return description{}, false
	}
	if binding := view.bindingByNode[name]; binding != nil {
		return view.describeBinding(binding, view.BindingValue(binding)), true
	}
	parent := name.parent
	switch {
	case name.role == RoleMethod && parent.kind == NodeFunctionStatement:
		return view.describeFunction(view.functionByNode[parent])
	case name.role != RoleName:
		return description{}, false
	case parent.kind == NodeMemberExpression && parent.role == RoleTarget && parent.parent.kind == NodeFunctionStatement:
		return view.describeFunction(view.functionByNode[parent.parent])
	case parent.kind != NodeMemberExpression && parent.kind != NodeMethodCallExpression:
		return description{}, false
	}
	access, ok := view.MemberOf(parent)
	if !ok || access.Status != MemberResolved {
		return description{}, false
	}
	if access.Member.kind != MemberTableField {
		return view.describeMember(access.Member), true
	}
	switch {
	case access.Value.kind == ValueFunction:
		return view.describeFunction(access.Value.function)
	case access.Value.Known():
		return description{code: []string{access.Name + ": " + describeValue(access.Value)}}, true
	}
	return description{}, false
}

// describeBinding describes a local name holding value.
func (view *SemanticView) describeBinding(binding *Binding, value Value) description {
	if value.kind == ValueFunction && len(value.function.entries) > 0 && view.members.profile.Chunk.Entry != nil {
		described, _ := view.describeFunction(value.function)
		return described
	}
	described := description{code: []string{bindingHeadline(binding, value)}}
	if value.kind == ValueTyped && value.member != nil {
		described.detail = value.member.detail
	}
	return described
}

// describeFunction describes a function of the document, with the typed
// signature of every entry the profile binds it to.
func (view *SemanticView) describeFunction(function *Function) (description, bool) {
	if function == nil {
		return description{}, false
	}
	described := description{code: []string{"function " + functionCallable(function).label}}
	for _, entry := range function.entries {
		if entry.hasContract(view.members.profile.Chunk) {
			described.code = append(described.code, "entry "+entryCallable(entry.Name, entry.Entry).label)
		}
		if !entry.Available {
			failed := view.context.failures(entry.Entry.When, entry.Entry.AnyOf)
			described.unavailable = append(described.unavailable, failureReason(failed))
		}
	}
	return described, true
}
