package lsp

import "github.com/cafecito-games/luascript/pkg/analysis"

// Each annotated workspace edit describes one operation. The ID is local to
// that edit, so all its changes can use the same deterministic ID.
const operationAnnotationID = "operation"

type protocolChangeAnnotation struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

type protocolVersionedWorkspaceEdit[Edit any] struct {
	DocumentChanges   []protocolDocumentEdit[Edit]        `json:"documentChanges"`
	ChangeAnnotations map[string]protocolChangeAnnotation `json:"changeAnnotations,omitempty"`
}

type protocolDocumentEdit[Edit any] struct {
	TextDocument analysis.VersionedTextDocumentIdentifier `json:"textDocument"`
	Edits        []Edit                                   `json:"edits"`
}

type protocolAnnotatedTextEdit struct {
	analysis.TextEdit
	AnnotationID string `json:"annotationId"`
}

// annotateWorkspaceEdit adds a preview to a validated, versioned edit for
// one document. Empty or legacy results keep their original protocol form.
func annotateWorkspaceEdit(edit *analysis.WorkspaceEdit, annotation protocolChangeAnnotation) any {
	if annotation.Label == "" || edit == nil || len(edit.DocumentChanges) != 1 || len(edit.DocumentChanges[0].Edits) == 0 {
		return edit
	}

	document := edit.DocumentChanges[0]
	edits := make([]protocolAnnotatedTextEdit, len(document.Edits))
	for index, change := range document.Edits {
		edits[index] = protocolAnnotatedTextEdit{TextEdit: change, AnnotationID: operationAnnotationID}
	}
	return protocolVersionedWorkspaceEdit[protocolAnnotatedTextEdit]{
		DocumentChanges:   []protocolDocumentEdit[protocolAnnotatedTextEdit]{{TextDocument: document.TextDocument, Edits: edits}},
		ChangeAnnotations: map[string]protocolChangeAnnotation{operationAnnotationID: annotation},
	}
}
