package analysis

import (
	"errors"
	"fmt"
	"strings"
)

// ErrInvalidQueryOptions reports options a cursor query cannot honor.
var ErrInvalidQueryOptions = errors.New("invalid query options")

// MarkupKind names the format of documentation text. The values are the
// protocol's.
type MarkupKind string

const (
	// MarkupPlainText is unformatted text. It is the format used when an
	// option leaves the kind empty, because a client must announce that it
	// renders Markdown.
	MarkupPlainText MarkupKind = "plaintext"
	// MarkupMarkdown is Markdown.
	MarkupMarkdown MarkupKind = "markdown"
)

// MarkupContent is documentation text in a stated format. It encodes as the
// protocol's {"kind":"markdown","value":"..."}.
type MarkupContent struct {
	Kind  MarkupKind `json:"kind"`
	Value string     `json:"value"`
}

// TextEdit replaces a range of the document with new text. It encodes as
// the protocol's {"range":{...},"newText":"..."}.
type TextEdit struct {
	Range   Range  `json:"range"`
	NewText string `json:"newText"`
}

// resolveMarkupKind applies the plain text default and rejects a format
// the package cannot produce.
func resolveMarkupKind(kind MarkupKind) (MarkupKind, error) {
	switch kind {
	case "", MarkupPlainText:
		return MarkupPlainText, nil
	case MarkupMarkdown:
		return MarkupMarkdown, nil
	}
	return "", fmt.Errorf("%w: unsupported markup kind %q", ErrInvalidQueryOptions, string(kind))
}

// checkCursor rejects an offset no cursor can be at.
func (view *SemanticView) checkCursor(offset int) error {
	return view.snapshot.sourceMap.CheckOffset(offset)
}

// rangeOf converts a span of the view's source, which is always valid for a
// span taken from its tokens or from a checked cursor.
func (view *SemanticView) rangeOf(span Span) Range {
	converted, err := view.snapshot.sourceMap.SpanToRange(span)
	if err != nil {
		panic("analysis: span outside its own source: " + err.Error())
	}
	return converted
}

// markdownEscaper neutralizes the Markdown syntax of text that a document
// or a profile supplies as plain text.
var markdownEscaper = strings.NewReplacer(
	`\`, `\\`, "`", "\\`", `*`, `\*`, `_`, `\_`, `[`, `\[`, `]`, `\]`,
	`<`, `\<`, `>`, `\>`, `#`, `\#`, `|`, `\|`, `~`, `\~`,
)

// codeFence returns a backtick fence longer than any backtick run in code,
// so that code cannot close its own block.
func codeFence(code string) string {
	longest, run := 0, 0
	for index := 0; index < len(code); index++ {
		if code[index] != '`' {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	return strings.Repeat("`", max(3, longest+1))
}

// description is everything a query can say about one declaration. Each
// part is optional.
type description struct {
	// code holds lines of Lua-like display text, the headline first.
	code []string
	// summary and documentation come from a declaration: plain text and
	// Markdown.
	summary       string
	documentation string
	// detail is the plain display detail a document attaches to a symbol or
	// a context field.
	detail string
	// unavailable lists why the declaration's gate fails.
	unavailable []string
}

// prose renders the summary and the documentation, which is what a
// completion item and a signature document. It returns nil for nothing.
func (described description) prose(kind MarkupKind) *MarkupContent {
	var paragraphs []string
	for _, paragraph := range []string{described.summary, described.documentation} {
		if paragraph != "" {
			paragraphs = append(paragraphs, paragraph)
		}
	}
	if len(paragraphs) == 0 {
		return nil
	}
	return &MarkupContent{Kind: kind, Value: strings.Join(paragraphs, "\n\n")}
}

// render lays out every part: the code block, summary, documentation,
// document detail and availability, separated by blank lines.
func (described description) render(kind MarkupKind) MarkupContent {
	markdown := kind == MarkupMarkdown
	var paragraphs []string
	if len(described.code) > 0 {
		code := strings.Join(described.code, "\n")
		if markdown {
			fence := codeFence(code)
			code = fence + "lua\n" + code + "\n" + fence
		}
		paragraphs = append(paragraphs, code)
	}
	for _, paragraph := range []string{described.summary, described.documentation} {
		if paragraph != "" {
			paragraphs = append(paragraphs, paragraph)
		}
	}
	if described.detail != "" {
		detail := described.detail
		if markdown {
			detail = markdownEscaper.Replace(detail)
		}
		paragraphs = append(paragraphs, detail)
	}
	if len(described.unavailable) > 0 {
		reasons := strings.Join(described.unavailable, "; ")
		if markdown {
			paragraphs = append(paragraphs, "**Unavailable:** "+markdownEscaper.Replace(reasons))
		} else {
			paragraphs = append(paragraphs, "Unavailable: "+reasons)
		}
	}
	return MarkupContent{Kind: kind, Value: strings.Join(paragraphs, "\n\n")}
}

// parameterText renders a declared parameter as Type.String renders the
// parameters of a function type.
func parameterText(parameter Parameter) string {
	suffix := ""
	switch {
	case parameter.Variadic:
		suffix = "..."
	case parameter.Optional:
		suffix = "?"
	}
	return parameter.Name + suffix + ": " + parameter.Type.String()
}

// callableText is the display text of something callable, with the byte
// span of each parameter inside it.
type callableText struct {
	label      string
	parameters []Span
}

// typedCallable renders name with a typed signature in the vocabulary of
// Type.String, such as `Bag:take(item: symbol("items"), count: integer) ->
// ()`. A non-empty self is listed as the first parameter.
func typedCallable(name, self string, signature Signature) callableText {
	var builder strings.Builder
	var spans []Span
	builder.WriteString(name)
	builder.WriteString("(")
	write := func(text string) {
		if len(spans) > 0 {
			builder.WriteString(", ")
		}
		start := builder.Len()
		builder.WriteString(text)
		spans = append(spans, Span{Start: start, End: builder.Len()})
	}
	if self != "" {
		write("self: " + self)
	}
	for _, parameter := range signature.Params {
		write(parameterText(parameter))
	}
	builder.WriteString(") -> (")
	for index, result := range signature.Returns {
		if index > 0 {
			builder.WriteString(", ")
		}
		builder.WriteString(result.String())
	}
	builder.WriteString(")")
	return callableText{label: builder.String(), parameters: spans}
}

// namedCallable renders name with a list of bare parameter names, such as
// "helper(first, second, ...)".
func namedCallable(name string, parameters []string) callableText {
	var builder strings.Builder
	spans := make([]Span, 0, len(parameters))
	builder.WriteString(name)
	builder.WriteString("(")
	for index, parameter := range parameters {
		if index > 0 {
			builder.WriteString(", ")
		}
		start := builder.Len()
		builder.WriteString(parameter)
		spans = append(spans, Span{Start: start, End: builder.Len()})
	}
	builder.WriteString(")")
	return callableText{label: builder.String(), parameters: spans}
}

// parameterNames lists the declared names for a bare parameter list, with
// "..." for a variadic parameter.
func parameterNames(parameters []Parameter) []string {
	names := make([]string, len(parameters))
	for index, parameter := range parameters {
		names[index] = parameter.Name
		if parameter.Variadic {
			names[index] = "..."
		}
	}
	return names
}

func typeList(types []Type) string {
	return strings.Join(describeTypes(types), ", ")
}

// qualifiedName names a member the way a script reaches it from its owner.
func qualifiedName(member *Member) string {
	switch member.kind {
	case MemberMethod:
		return member.owner + ":" + member.name
	case MemberField, MemberContextField, MemberSymbol:
		return member.owner + "." + member.name
	case MemberBuiltin:
		return member.path
	}
	return member.name
}

// directSignature returns the signature of a member that is itself
// callable. An optional function is not: calling it needs a nil check.
func directSignature(member *Member) *Signature {
	switch {
	case member.kind == MemberMethod:
		return member.signature
	case member.declared.Kind() == TypeKindFunction:
		return member.declared.Function
	}
	return nil
}

// builtinDeclaration returns the display declaration of a builtin without
// the empty body a definition file needs.
func builtinDeclaration(member *Member) string {
	if member.display == "" {
		return member.path
	}
	return strings.TrimSuffix(member.display, " end")
}

// builtinCallable reads the parameter list off the display declaration of a
// function builtin, such as "function string.rep(s, n, sep) end". The text
// is display metadata of this package's own catalog. It returns false for a
// builtin that is not declared as a function.
func builtinCallable(member *Member) (callableText, bool) {
	declaration, isFunction := strings.CutPrefix(builtinDeclaration(member), "function ")
	if !isFunction {
		return callableText{}, false
	}
	opening := strings.IndexByte(declaration, '(')
	if opening < 0 || !strings.HasSuffix(declaration, ")") {
		return callableText{}, false
	}
	var parameters []string
	if list := declaration[opening+1 : len(declaration)-1]; strings.TrimSpace(list) != "" {
		for parameter := range strings.SplitSeq(list, ",") {
			parameters = append(parameters, strings.TrimSpace(parameter))
		}
	}
	return namedCallable(declaration[:opening], parameters), true
}

// typedHeadline is the one-line typed display text of a host declaration.
func typedHeadline(member *Member) string {
	name := qualifiedName(member)
	if signature := directSignature(member); signature != nil {
		return typedCallable(name, "", *signature).label
	}
	if member.declared.Kind() == TypeKindInvalid {
		return name
	}
	return name + ": " + member.declared.String()
}

// headline is the one line that stands for a member wherever a single line
// is shown: the display signature its declaration supplies, otherwise text
// derived from the typed data.
func headline(member *Member) string {
	if member.kind == MemberBuiltin {
		return builtinDeclaration(member)
	}
	if member.display != "" {
		return member.display
	}
	return typedHeadline(member)
}

// describeMember collects what a host or sandbox declaration says about
// itself. It does not cover a field of a document table, which declares
// nothing.
func (view *SemanticView) describeMember(member *Member) description {
	described := description{
		summary:       member.summary,
		documentation: member.documentation,
		detail:        member.detail,
	}
	if member.kind == MemberBuiltin {
		if entry, ok := view.members.catalog.entries[member.path]; ok {
			described.code = append(described.code, entry.Annotations...)
		}
		described.code = append(described.code, builtinDeclaration(member))
	} else {
		typed := typedHeadline(member)
		if member.display != "" && member.display != typed {
			described.code = append(described.code, member.display)
		}
		described.code = append(described.code, typed)
	}
	if !member.available {
		for _, failed := range view.context.FailedConditions(member.gate) {
			described.unavailable = append(described.unavailable, failed.String())
		}
	}
	return described
}

// functionParameterNames lists the parameters a document function declares,
// with "..." for a vararg. An implicit self is listed only when asked for.
func functionParameterNames(function *Function, withSelf bool) []string {
	var names []string
	for _, parameter := range function.parameters {
		if parameter.kind == BindingImplicitSelf && !withSelf {
			continue
		}
		names = append(names, parameter.name)
	}
	if function.Variadic() {
		names = append(names, "...")
	}
	return names
}

func declaresImplicitSelf(function *Function) bool {
	return len(function.parameters) > 0 && function.parameters[0].kind == BindingImplicitSelf
}

// functionCallable renders a document function under its declared name, or
// as "function" when it has none.
func functionCallable(function *Function) callableText {
	name := function.name
	if name == "" {
		name = "function"
	}
	return namedCallable(name, functionParameterNames(function, false))
}

// entryCallable renders a profile entry with its typed parameters and
// results.
func entryCallable(name string, entry Entry) callableText {
	return typedCallable(name, "", Signature{Params: entry.Params, Returns: entry.Returns})
}

// bindingHeadline renders a local name with the value it holds, such as
// "local bag: Bag", "parameter ctx: Context" or "local function helper(a)".
func bindingHeadline(binding *Binding, value Value) string {
	if value.kind == ValueFunction && (binding.kind == BindingLocalFunction || value.function.name == binding.name) {
		return "local function " + namedCallable(binding.name, functionParameterNames(value.function, false)).label
	}
	word := "local"
	switch binding.kind {
	case BindingParameter, BindingImplicitSelf, BindingVarargParameter:
		word = "parameter"
	}
	if !value.Known() {
		return word + " " + binding.name
	}
	return word + " " + binding.name + ": " + describeValue(value)
}
