package analysis

import (
	"encoding/json"
	"strings"
)

// SignatureHelpOptions carries what a client negotiated for signature help.
type SignatureHelpOptions struct {
	// DocumentationFormat is the format of a signature's documentation.
	// Empty means MarkupPlainText.
	DocumentationFormat MarkupKind
	// LabelOffsetSupport reports that the client accepts a parameter label
	// as a pair of offsets into the signature label. Without it a parameter
	// label is the parameter's text.
	LabelOffsetSupport bool
}

// SignatureHelp is the signature of the call a cursor is in. It encodes as
// a protocol SignatureHelp. A nil *SignatureHelp, which encodes as null,
// means the cursor is in no call the analysis can describe.
type SignatureHelp struct {
	// Signatures holds exactly one signature: a call resolves to one
	// declaration or to none.
	Signatures      []SignatureInformation `json:"signatures"`
	ActiveSignature int                    `json:"activeSignature"`
	// ActiveParameter is the zero-based index into the signature's
	// Parameters of the argument the cursor is at. It equals the number of
	// parameters when the cursor is at an argument the signature does not
	// declare.
	ActiveParameter int `json:"activeParameter"`
}

// SignatureInformation is one callable signature.
type SignatureInformation struct {
	// Label is the display text of the whole signature.
	Label string `json:"label"`
	// Documentation is the declaration's summary and documentation, or nil
	// when it has neither.
	Documentation *MarkupContent `json:"documentation,omitempty"`
	// Parameters are the parameters in call order. It is never nil.
	Parameters []ParameterInformation `json:"parameters"`
}

// ParameterInformation is one parameter of a signature.
type ParameterInformation struct {
	Label ParameterLabel `json:"label"`
}

// ParameterLabel locates a parameter inside its signature label. It encodes
// as the pair [Start, End] when Offsets is set and as the string Text
// otherwise, the two forms the protocol allows.
type ParameterLabel struct {
	// Text is the parameter as the signature label writes it.
	Text string
	// Start and End are the half-open range of Text inside the signature
	// label, in UTF-16 code units.
	Start int
	End   int
	// Offsets selects the offset encoding.
	Offsets bool
}

// MarshalJSON encodes the label in the form Offsets selects.
func (label ParameterLabel) MarshalJSON() ([]byte, error) {
	if label.Offsets {
		return json.Marshal([2]int{label.Start, label.End})
	}
	return json.Marshal(label.Text)
}

// SignatureHelp describes the innermost call whose parentheses a cursor at
// the byte offset is inside, as SemanticView.CallAt finds it, and selects
// the parameter of the argument the cursor is at. Commas in strings,
// comments and nested expressions do not count.
//
// A host declaration is labeled with its display signature when it declares
// one that names every parameter, in order, between its parentheses.
// Otherwise the label is derived from its types, such as
// `Player:quest(q: symbol("quests")) -> (Quest)`. A colon call lists no
// self. A method called with a dot lists "self" first, so the receiver
// argument selects it. A sandbox function is labeled with its declaration
// and a function of the document with its name and parameter names. The
// string library called through a string value with a colon, and a
// function declared with a colon but called with a dot or the reverse,
// shift the active parameter by the receiver. Arguments past a variadic
// parameter stay on it.
//
// It returns nil, without an error, outside a call and for a callee the
// analysis cannot name. It fails for an offset outside the source or inside
// a UTF-8 sequence and for invalid options. The result depends only on the
// view, the offset and the options.
func (view *SemanticView) SignatureHelp(offset int, options SignatureHelpOptions) (*SignatureHelp, error) {
	if err := view.checkCursor(offset); err != nil {
		return nil, err
	}
	format, err := resolveMarkupKind(options.DocumentationFormat)
	if err != nil {
		return nil, err
	}
	call, argument, ok := view.CallAt(offset)
	if !ok {
		return nil, nil
	}
	callable, shift, variadic, ok := view.callSignature(call)
	if !ok {
		return nil, nil
	}
	information := SignatureInformation{
		Label:      callable.label,
		Parameters: make([]ParameterInformation, len(callable.parameters)),
	}
	if call.Member != nil {
		information.Documentation = view.describeMember(call.Member).prose(format)
	}
	for index, span := range callable.parameters {
		information.Parameters[index].Label = ParameterLabel{
			Text:    callable.label[span.Start:span.End],
			Start:   utf16Length(callable.label[:span.Start]),
			End:     utf16Length(callable.label[:span.End]),
			Offsets: options.LabelOffsetSupport,
		}
	}
	active := argument + shift
	count := len(callable.parameters)
	switch {
	case active < 0:
		active = count
	case active >= count && variadic:
		active = count - 1
	case active > count:
		active = count
	}
	return &SignatureHelp{
		Signatures:      []SignatureInformation{information},
		ActiveParameter: active,
	}, nil
}

// callSignature renders the declaration a call invokes. shift is added to
// the index of a written argument to find its parameter in the rendering,
// and variadic reports that the last parameter takes every further
// argument.
func (view *SemanticView) callSignature(call Call) (callable callableText, shift int, variadic bool, ok bool) {
	switch {
	case call.Signature != nil && call.Member != nil:
		signature := *call.Signature
		variadic = len(signature.Params) > 0 && signature.Params[len(signature.Params)-1].Variadic
		if call.ParameterOffset < 0 && call.Member.kind == MemberMethod {
			// The method is called with a dot, so the receiver is written
			// as the first argument.
			name := call.Member.owner + "." + call.Member.name
			return typedCallable(name, call.Member.owner, signature), 0, variadic, true
		}
		if displayed, located := displayCallable(call.Member.display, signature); located {
			return displayed, call.ParameterOffset, variadic, true
		}
		return typedCallable(qualifiedName(call.Member), "", signature), call.ParameterOffset, variadic, true
	case call.Signature != nil:
		// A function value with a declared signature and no declaration of
		// its own, such as the function a host method returns.
		signature := *call.Signature
		variadic = len(signature.Params) > 0 && signature.Params[len(signature.Params)-1].Variadic
		name := "function"
		if callee := call.Node.ChildWithRole(RoleCallee); callee != nil && callee.kind == NodeNameExpression {
			name = callee.Text()
		}
		return typedCallable(name, "", signature), call.ParameterOffset, variadic, true
	case call.Member != nil && call.Member.kind == MemberBuiltin:
		callable, ok = builtinCallable(call.Member)
		if !ok {
			return callableText{}, 0, false, false
		}
		count := len(callable.parameters)
		variadic = count > 0 && callable.label[callable.parameters[count-1].Start:callable.parameters[count-1].End] == "..."
		if call.Method {
			shift = 1
		}
		return callable, shift, variadic, true
	case call.Function != nil:
		function := call.Function
		name := function.name
		if name == "" {
			name = "function"
		}
		// A function declared with a colon and called with a dot takes its
		// receiver as a written argument. The reverse passes a receiver the
		// declaration lists as its first parameter.
		withSelf := declaresImplicitSelf(function) && !call.Method
		switch {
		case withSelf:
			name = strings.Replace(name, ":", ".", 1)
		case call.Method && !declaresImplicitSelf(function):
			shift = 1
		}
		return namedCallable(name, functionParameterNames(function, withSelf)), shift, function.Variadic(), true
	}
	return callableText{}, 0, false, false
}

// displayCallable locates every declared parameter in a display signature,
// by name, in order and as whole words between its first "(" and its last
// ")". It reports false when the display text does not name them all, in
// which case it cannot carry parameter highlights.
func displayCallable(display string, signature Signature) (callableText, bool) {
	opening := strings.IndexByte(display, '(')
	closing := strings.LastIndexByte(display, ')')
	if display == "" || opening < 0 || closing < opening {
		return callableText{}, false
	}
	spans := make([]Span, 0, len(signature.Params))
	position := opening + 1
	for _, parameter := range signature.Params {
		name := parameter.Name
		if parameter.Variadic {
			name = "..."
		}
		found := false
		for position < closing {
			start := strings.Index(display[position:closing], name)
			if start < 0 {
				break
			}
			start += position
			end := start + len(name)
			position = end
			if isWholeWord(display, start, end) {
				spans = append(spans, Span{Start: start, End: end})
				found = true
				break
			}
		}
		if !found {
			return callableText{}, false
		}
	}
	return callableText{label: display, parameters: spans}, true
}

// isWholeWord reports whether text[start:end] is not part of a longer
// identifier.
func isWholeWord(text string, start, end int) bool {
	if start > 0 && isIdentifierByte(text[start-1]) && isIdentifierByte(text[start]) {
		return false
	}
	return end >= len(text) || !isIdentifierByte(text[end]) || !isIdentifierByte(text[end-1])
}
