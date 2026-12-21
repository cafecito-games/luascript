package analysis

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"unicode/utf8"
)

// apiTypeDeclaration identifies a profile type, which is not a value member.
const apiTypeDeclaration MemberKind = 0

// APIDeclaration identifies one sandbox or host declaration. Its identity
// can be looked up in an API document rendered from the same profile.
type APIDeclaration struct {
	kind  MemberKind
	owner string
	name  string
}

// APIDeclarationAt identifies the API declaration the name at offset
// resolves to. It reports no declaration for locals, document-owned
// members, symbols, unavailable declarations or unresolved names.
func (view *SemanticView) APIDeclarationAt(offset int) (APIDeclaration, bool) {
	if view.checkCursor(offset) != nil {
		return APIDeclaration{}, false
	}
	name, found := view.nameAt(offset, true)
	if !found {
		return APIDeclaration{}, false
	}
	var member *Member
	if name.kind == NodeNameExpression {
		binding, reference := view.references[name]
		if reference && binding == nil && !assigns(name) {
			_, member, _ = view.resolveGlobal(name.Text())
		}
	} else if access, ok := view.accesses[name.parent]; ok && access.nameNode == name &&
		access.status == MemberResolved && !assigns(name.parent) {
		span := fieldNameSpan(name)
		if offset >= span.Start && offset <= span.End {
			member = access.member
		}
	}
	if member == nil || !member.available {
		return APIDeclaration{}, false
	}
	switch member.kind {
	case MemberBuiltin, MemberGlobal, MemberField, MemberMethod:
		return APIDeclaration{kind: member.kind, owner: member.owner, name: member.name}, true
	default:
		return APIDeclaration{}, false
	}
}

// APIDocument is a generated Lua declaration file and its index. All ranges
// refer to the names in Text and use UTF-16 coordinates.
type APIDocument struct {
	text   string
	ranges map[APIDeclaration]Range
}

// Text returns the complete generated Lua declaration file.
func (document *APIDocument) Text() string { return document.text }

// RangeOf returns the selection range of declaration in the file.
func (document *APIDocument) RangeOf(declaration APIDeclaration) (Range, bool) {
	at, ok := document.ranges[declaration]
	return at, ok
}

// ErrAPIDocumentLimit reports that a complete declaration file would exceed
// the caller's text limit.
var ErrAPIDocumentLimit = errors.New("generated API document exceeds its text limit")

// RenderAPIDocument renders the effective sandbox and the profile's
// globals, types and members. No document context is needed. The result
// fits maxBytes or the function returns ErrAPIDocumentLimit.
func (validated *ValidatedProfile) RenderAPIDocument(ctx context.Context, maxBytes int) (*APIDocument, error) {
	writer := apiDocumentWriter{ctx: ctx, remaining: maxBytes, ranges: make(map[APIDeclaration]Range)}
	writer.write("---@meta\n\n-- LuaScript sandbox\n\n")
	for builtin := range validated.sandbox.apiEntries() {
		writer.builtin(builtin)
		if writer.err != nil {
			return nil, writer.err
		}
	}

	writer.write("-- Host API\n\n")
	for _, name := range validated.GlobalNames() {
		global := validated.profile.Globals[name]
		writer.documentation(global.Summary)
		writer.documentation(global.Documentation)
		id := APIDeclaration{kind: MemberGlobal, name: name}
		if global.Type.Kind() == TypeKindFunction {
			writer.function(id, "", *global.Type.Function)
		} else {
			writer.write("---@type ", global.Type.String(), "\n")
			writer.declaration(id, "", " = nil\n")
		}
		writer.write("\n")
		if writer.err != nil {
			return nil, writer.err
		}
	}
	for _, owner := range validated.TypeNames() {
		writer.object(owner, validated.profile.Types[owner])
		if writer.err != nil {
			return nil, writer.err
		}
	}
	if writer.err != nil {
		return nil, writer.err
	}
	return &APIDocument{text: writer.text.String(), ranges: writer.ranges}, nil
}

// APIDocumentIdentity identifies the immutable inputs to RenderAPIDocument.
// It includes the profile and live catalog data so a location is specific
// to both. The profile encoding orders map keys and the catalog orders its
// entries. The exclusion array is normalized to its effective order.
func (validated *ValidatedProfile) APIDocumentIdentity(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	profile := validated.profile
	profile.Sandbox.Exclude = validated.sandbox.excluded
	if err := encoder.Encode(profile); err != nil {
		return "", err
	}
	for entry := range validated.sandbox.apiEntries() {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if err := encoder.Encode(entry); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func (catalog *Catalog) apiEntries() iter.Seq[CatalogEntry] {
	return func(yield func(CatalogEntry) bool) {
		for _, name := range catalog.globals {
			if !yield(catalog.entries[name]) {
				return
			}
			for _, member := range catalog.members[name] {
				if !yield(catalog.entries[name+"."+member]) {
					return
				}
			}
		}
	}
}

type apiDocumentWriter struct {
	ctx       context.Context
	text      strings.Builder
	remaining int
	err       error
	position  Position
	ranges    map[APIDeclaration]Range
}

func (writer *apiDocumentWriter) write(parts ...string) {
	if writer.err != nil {
		return
	}
	if err := writer.ctx.Err(); err != nil {
		writer.err = err
		return
	}
	for _, part := range parts {
		if len(part) > writer.remaining {
			writer.err = ErrAPIDocumentLimit
			return
		}
		writer.remaining -= len(part)
		writer.text.WriteString(part)
		if last := strings.LastIndexByte(part, '\n'); last >= 0 {
			writer.position.Line += strings.Count(part, "\n")
			writer.position.Character = utf16Length(part[last+1:])
		} else {
			writer.position.Character += utf16Length(part)
		}
	}
}

func (writer *apiDocumentWriter) documentation(text string) {
	if writer.err != nil {
		return
	}
	if len(text) > writer.remaining {
		writer.err = ErrAPIDocumentLimit
		return
	}
	for text != "" {
		end := strings.IndexAny(text, "\r\n")
		line := text
		if end >= 0 {
			line = text[:end]
		}
		if !utf8.ValidString(line) {
			// Match the JSON encoder's replacement of each invalid byte.
			line = string([]rune(line))
		}
		writer.write("-- ", line, "\n")
		if end < 0 || writer.err != nil {
			return
		}
		cr := text[end] == '\r'
		text = text[end+1:]
		if cr {
			text, _ = strings.CutPrefix(text, "\n")
		}
	}
}

func (writer *apiDocumentWriter) declaration(id APIDeclaration, prefix, suffix string) {
	writer.write(prefix)
	start := writer.position
	writer.write(id.name)
	if writer.err == nil {
		writer.ranges[id] = Range{Start: start, End: writer.position}
	}
	writer.write(suffix)
}

func (writer *apiDocumentWriter) builtin(entry CatalogEntry) {
	writer.documentation(entry.Summary)
	for _, annotation := range entry.Annotations {
		writer.write(annotation, "\n")
	}
	prefix := ""
	if entry.Library != "" {
		prefix = entry.Library + "."
	}
	declaration := entry.Declaration
	if declaration == "" {
		switch entry.Kind {
		case CatalogFunction:
			declaration = "function " + entry.Path + "(...) end"
		case CatalogLibrary, CatalogEnvironment:
			declaration = entry.Path + " = {}"
		default:
			declaration = entry.Path + " = nil"
		}
	}
	if strings.HasPrefix(declaration, "function ") {
		prefix = "function " + prefix
	}
	suffix, ok := strings.CutPrefix(declaration, prefix+entry.Name)
	if !ok {
		// An annotation may change independently of the runtime catalog.
		// Emit a declaration with the canonical name in that case.
		suffix = " = nil"
		prefix = strings.TrimPrefix(prefix, "function ")
	}
	writer.declaration(APIDeclaration{kind: MemberBuiltin, owner: entry.Library, name: entry.Name}, prefix, suffix)
	writer.write("\n\n")
}

func (writer *apiDocumentWriter) object(owner string, definition TypeDefinition) {
	writer.declaration(APIDeclaration{kind: apiTypeDeclaration, name: owner}, "---@class ", "\n")
	for _, name := range sortedNames(definition.Fields) {
		field := definition.Fields[name]
		writer.documentation(field.Summary)
		writer.documentation(field.Documentation)
		writer.declaration(APIDeclaration{kind: MemberField, owner: owner, name: name}, "---@field ", " "+field.Type.String()+"\n")
		if writer.err != nil {
			return
		}
	}
	writer.write("local ", owner, " = {}\n\n")
	for _, name := range sortedNames(definition.Methods) {
		method := definition.Methods[name]
		writer.documentation(method.Summary)
		writer.documentation(method.Documentation)
		writer.function(APIDeclaration{kind: MemberMethod, owner: owner, name: name}, owner+":", Signature{Params: method.Params, Returns: method.Returns})
		writer.write("\n")
		if writer.err != nil {
			return
		}
	}
}

func (writer *apiDocumentWriter) function(id APIDeclaration, owner string, signature Signature) {
	parameters := make([]string, 0, len(signature.Params))
	for _, param := range signature.Params {
		name, label := param.Name, param.Name
		switch {
		case param.Variadic:
			name, label = "...", "..."
		case param.Optional:
			label += "?"
		}
		parameters = append(parameters, name)
		writer.write("---@param ", label, " ", param.Type.String(), "\n")
		if writer.err != nil {
			return
		}
	}
	for _, result := range signature.Returns {
		writer.write("---@return ", result.String(), "\n")
		if writer.err != nil {
			return
		}
	}
	writer.declaration(id, "function "+owner, "("+strings.Join(parameters, ", ")+") end\n")
}
