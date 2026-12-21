package analysis

import (
	"errors"
	"fmt"
	"strings"
)

// ErrRenameRejected reports a rename the analysis will not perform: the
// cursor is not on a local, the new name is not a usable name, or the
// renamed document would bind some name differently. The error text says
// which.
var ErrRenameRejected = errors.New("rename rejected")

// RenameOptions carries the parameters of a rename.
type RenameOptions struct {
	// URI is the URI the edit names the document by. The analysis never
	// reads it.
	URI string
	// NewName is the name to give the local.
	NewName string
	// DocumentVersion is the version of the text the view was built from,
	// for a client that applies versioned document changes. With it the
	// edit is encoded as documentChanges carrying that version, which lets
	// the client refuse an edit computed from text it has since changed.
	// Without it the edit is encoded as changes.
	DocumentVersion *int
}

// VersionedTextDocumentIdentifier names one version of a document. It
// encodes as the protocol's OptionalVersionedTextDocumentIdentifier.
type VersionedTextDocumentIdentifier struct {
	URI     string `json:"uri"`
	Version int    `json:"version"`
}

// TextDocumentEdit is a list of edits to one version of a document. It
// encodes as the protocol's TextDocumentEdit.
type TextDocumentEdit struct {
	TextDocument VersionedTextDocumentIdentifier `json:"textDocument"`
	Edits        []TextEdit                      `json:"edits"`
}

// WorkspaceEdit contains edits for one document. Exactly one member is
// set, and the value encodes as the protocol's WorkspaceEdit.
type WorkspaceEdit struct {
	// Changes maps the document's URI to its edits.
	Changes map[string][]TextEdit `json:"changes,omitempty"`
	// DocumentChanges holds the same edits for one document version.
	DocumentChanges []TextDocumentEdit `json:"documentChanges,omitempty"`
}

// NewWorkspaceEdit wraps edits in the caller's order for a single document.
// A document version selects DocumentChanges, and nil selects Changes.
func NewWorkspaceEdit(uri string, edits []TextEdit, documentVersion *int) *WorkspaceEdit {
	if documentVersion != nil {
		return &WorkspaceEdit{DocumentChanges: []TextDocumentEdit{{
			TextDocument: VersionedTextDocumentIdentifier{URI: uri, Version: *documentVersion},
			Edits:        edits,
		}}}
	}
	return &WorkspaceEdit{Changes: map[string][]TextEdit{uri: edits}}
}

func rejectRename(format string, arguments ...any) error {
	return fmt.Errorf("%w: %s", ErrRenameRejected, fmt.Sprintf(format, arguments...))
}

// PrepareRenameResult identifies the occurrence to select and its current
// spelling to show in the rename prompt.
type PrepareRenameResult struct {
	Range       Range  `json:"range"`
	Placeholder string `json:"placeholder"`
}

// PrepareRename returns the range and spelling of a renameable local or
// upvalue at the cursor, which touches an identifier as it does for Rename.
// An ineligible cursor returns nil and an invalid byte offset returns an
// error. Rename rechecks the target and checks the proposed name separately.
func (view *SemanticView) PrepareRename(offset int) (*PrepareRenameResult, error) {
	name, binding, err := view.renameBindingAt(offset)
	if err != nil {
		if errors.Is(err, ErrRenameRejected) {
			return nil, nil
		}
		return nil, err
	}
	span := identifierSpan(name)
	if offset < span.Start || offset > span.End || binding.name == environmentName {
		return nil, nil
	}
	if err := view.checkRenameScope(binding.name, binding.name); err != nil {
		return nil, nil
	}
	return &PrepareRenameResult{Range: view.rangeOf(span), Placeholder: binding.name}, nil
}

// renameBindingAt finds an explicitly declared binding and the occurrence at
// the cursor. The caller checks what the rest of the document means for it.
func (view *SemanticView) renameBindingAt(offset int) (*Node, *Binding, error) {
	if err := view.checkCursor(offset); err != nil {
		return nil, nil, err
	}
	name, found := view.identifierAt(offset)
	if !found {
		return nil, nil, rejectRename("there is no name at the cursor")
	}
	binding := view.bindingOfName(name)
	switch {
	case binding == nil:
		return nil, nil, rejectRename("%q is not a local of this document; only locals and upvalues can be renamed", name.Text())
	case binding.declaration == nil:
		return nil, nil, rejectRename("%q is implicit here and has no declaration to rename", binding.name)
	}
	return name, binding, nil
}

// Rename returns the edit that renames the local or upvalue at a cursor:
// its declaring name and every name expression bound to that declaration.
// Nothing else is edited, so a shadowing or shadowed local of the same
// spelling, a field, a global, a string and a comment keep their text. The
// cursor touches an identifier as it does for Hover.
//
// The rename is rejected with an error wrapping ErrRenameRejected when
//
//   - the cursor is not on a name the document declares as a local, which
//     includes globals, host and sandbox members, symbols, fields and an
//     implicit self,
//   - NewName is not a single identifier or is a reserved word,
//   - the old or the new name is _ENV, the name every global is read
//     through, so the rename would change what the globals refer to,
//   - the renamed document would be over the source byte limit the view
//     was analyzed under,
//   - the renamed document would bind any name differently, which is how
//     capture shows: a reference of the renamed local would reach another
//     declaration of the new name, or a reference of another name would
//     reach the renamed local,
//   - the document nests deeper than the syntax depth limit, past which
//     names are not reliably resolved,
//   - the document spells the old or the new name where the resolution of
//     locals does not account for it: in a global declaration, or in text
//     that recovery skipped.
//
// Capture is checked by resolving the names of the renamed text again and
// comparing every name with the original, which costs time linear in the
// source. Renaming to the current name returns nil, which encodes as null.
//
// It fails for an offset outside the source or inside a UTF-8 sequence. The
// result depends only on the view, the offset and the options.
func (view *SemanticView) Rename(offset int, options RenameOptions) (*WorkspaceEdit, error) {
	_, binding, err := view.renameBindingAt(offset)
	if err != nil {
		return nil, err
	}
	if err := view.checkNewName(options.NewName); err != nil {
		return nil, err
	}
	if options.NewName == binding.name {
		return nil, nil
	}
	if options.NewName == environmentName || binding.name == environmentName {
		// A global is read through whatever _ENV is in scope, which no
		// name in the source shows, so comparing the names cannot prove
		// that the globals keep their meaning.
		return nil, rejectRename("renaming %q to %q would change the environment globals are read from", binding.name, options.NewName)
	}
	if err := view.checkRenameScope(binding.name, options.NewName); err != nil {
		return nil, err
	}

	occurrences := bindingOccurrences(binding)
	// The active limit is the lower of the syntax ceiling and the profile's.
	limit := view.context.profile.MaxSourceBytes(view.snapshot.options.MaxSourceBytes)
	renamedBytes := len(view.snapshot.source) + len(occurrences)*(len(options.NewName)-len(binding.name))
	if renamedBytes > limit {
		return nil, rejectRename("the renamed document would be %d bytes, over the limit of %d bytes", renamedBytes, limit)
	}
	if err := view.checkBindingsSurvive(occurrences, options.NewName); err != nil {
		return nil, err
	}
	edits := make([]TextEdit, len(occurrences))
	for index, found := range occurrences {
		edits[index] = TextEdit{Range: view.rangeOf(found.span), NewText: options.NewName}
	}
	return NewWorkspaceEdit(options.URI, edits, options.DocumentVersion), nil
}

// checkNewName accepts a name the scanner reads as exactly one identifier
// under the view's compile options.
func (view *SemanticView) checkNewName(name string) error {
	scanned := scanSyntaxTokens(name, view.snapshot.options.ReservedGlobal)
	// The scan ends with a zero-width end marker after the tokens.
	if len(scanned.tokens) == 2 && len(scanned.comments) == 0 && len(scanned.recoveries) == 0 {
		only := scanned.tokens[0]
		whole := only.span.Start == 0 && only.span.End == len(name)
		switch {
		case whole && only.kind == TokenIdentifier:
			return nil
		case whole && only.kind == TokenKeyword:
			return rejectRename("%q is a reserved word", name)
		}
	}
	return rejectRename("%q is not a valid name", name)
}

// checkRenameScope rejects a document that exceeds the depth limit or spells
// either name where name resolution does not account for it. Text the parser left
// unparsed or skipped could hold a use the edit would miss or one it would
// capture. A global declaration of either name is refused as well: it
// changes what the name means for part of a block, and the rename stays out
// of a document that mixes the two meanings of one spelling.
func (view *SemanticView) checkRenameScope(oldName, newName string) error {
	snapshot := view.snapshot
	if snapshot.depthLimitHit {
		// Past the limit the parser reads the rest of a construct as loose
		// statements, so names there are resolved in the wrong scope.
		return rejectRename("the document nests deeper than %d syntax levels, so what its names refer to is not known",
			snapshot.options.MaxDepth)
	}
	owner := snapshot.root
	for index := 0; index < snapshot.significantCount; index++ {
		lexical := snapshot.tokens[index]
		if lexical.kind != TokenIdentifier {
			continue
		}
		text := snapshot.source[lexical.span.Start:lexical.span.End]
		if text != oldName && text != newName {
			continue
		}
		owner = owner.tokenOwner(index)
		switch owner.kind {
		case NodeAttribute:
			continue
		case NodeName:
			if owner.parent.kind != NodeGlobalStatement && owner.parent.kind != NodeGlobalFunctionStatement {
				continue
			}
			return rejectRename("%q is declared global at %s, which the analysis of locals does not account for",
				text, view.describeOffset(lexical.span.Start))
		case NodeNameExpression:
			if _, resolved := view.references[owner]; resolved {
				continue
			}
		}
		return rejectRename("%q at %s is in text the analysis could not place, so the rename could miss or capture it",
			text, view.describeOffset(lexical.span.Start))
	}
	return nil
}

// describeOffset renders an offset as a one-based line and column for a
// message, counting columns in UTF-16 code units as the protocol does.
func (view *SemanticView) describeOffset(offset int) string {
	position, err := view.snapshot.sourceMap.OffsetToPosition(offset)
	if err != nil {
		return fmt.Sprintf("offset %d", offset)
	}
	return fmt.Sprintf("line %d, column %d", position.Line+1, position.Character+1)
}

// lexicalBindings is the binding of every name of one snapshot, by token
// index, which stays comparable across a rename because a rename changes
// no token boundary but its own.
type lexicalBindings struct {
	// declarations maps the token of each declaring name to its binding's
	// index.
	declarations map[int]int
	// references maps the token of each name expression to the index of
	// the binding it resolves to, or to -1 for a global.
	references map[int]int
}

func resolveLexicalBindings(snapshot *SyntaxSnapshot) lexicalBindings {
	view := &SemanticView{
		snapshot:       snapshot,
		bindingByNode:  make(map[*Node]*Binding),
		functionByNode: make(map[*Node]*Function),
		references:     make(map[*Node]*Binding),
		scriptGlobals:  make(map[string]bool),
		loopAssigned:   make(map[*Node][]*Binding),
	}
	(&resolver{view: view, snapshot: snapshot, visible: make(map[string][]*Binding)}).run()
	return view.lexicalBindings()
}

func (view *SemanticView) lexicalBindings() lexicalBindings {
	resolved := lexicalBindings{
		declarations: make(map[int]int, len(view.bindingByNode)),
		references:   make(map[int]int, len(view.references)),
	}
	for declaration, binding := range view.bindingByNode {
		resolved.declarations[declaration.token] = binding.index
	}
	for reference, binding := range view.references {
		resolved.references[reference.token] = -1
		if binding != nil {
			resolved.references[reference.token] = binding.index
		}
	}
	return resolved
}

// checkBindingsSurvive applies the rename to a copy of the source and
// rejects it unless every token is the same kind of token as before and
// every name is bound exactly as before.
func (view *SemanticView) checkBindingsSurvive(occurrences []occurrence, newName string) error {
	snapshot := view.snapshot
	var renamed strings.Builder
	copied := 0
	for _, found := range occurrences {
		renamed.WriteString(snapshot.source[copied:found.span.Start])
		renamed.WriteString(newName)
		copied = found.span.End
	}
	renamed.WriteString(snapshot.source[copied:])

	after, err := ParseSyntax([]byte(renamed.String()), snapshot.options)
	if err != nil {
		return rejectRename("the renamed document cannot be analyzed: %v", err)
	}
	conflict := func(index int) error {
		return rejectRename("renaming to %q would change what the name at %s refers to",
			newName, view.describeOffset(snapshot.tokens[index].span.Start))
	}
	if after.significantCount != snapshot.significantCount || after.depthLimitHit {
		return rejectRename("renaming to %q would change how the document is read", newName)
	}
	for index := 0; index < snapshot.significantCount; index++ {
		if after.tokens[index].kind != snapshot.tokens[index].kind {
			return conflict(index)
		}
	}
	before, resolved := view.lexicalBindings(), resolveLexicalBindings(after)
	// Tokens are visited in order so that the same conflict is reported
	// for the same input.
	for index := 0; index < snapshot.significantCount; index++ {
		declaredBefore, wasDeclaration := before.declarations[index]
		declaredAfter, isDeclaration := resolved.declarations[index]
		boundBefore, wasReference := before.references[index]
		boundAfter, isReference := resolved.references[index]
		if wasDeclaration != isDeclaration || declaredBefore != declaredAfter ||
			wasReference != isReference || boundBefore != boundAfter {
			return conflict(index)
		}
	}
	return nil
}
