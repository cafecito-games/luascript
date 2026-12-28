package lsp

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

// The methods of the base protocol and of the LuaScript extension.
const (
	methodInitialize         = "initialize"
	methodInitialized        = "initialized"
	methodShutdown           = "shutdown"
	methodExit               = "exit"
	methodCancelRequest      = "$/cancelRequest"
	methodDidOpen            = "textDocument/didOpen"
	methodDidChange          = "textDocument/didChange"
	methodDidClose           = "textDocument/didClose"
	methodPublishDiagnostics = "textDocument/publishDiagnostics"
	methodShowMessage        = "window/showMessage"
	// MethodSetDocumentContext is the notification with params
	// {uri, context} that replaces the whole document context of one open
	// document.
	MethodSetDocumentContext = "luascript/setDocumentContext"
	methodSetDocumentContext = MethodSetDocumentContext
)

const (
	positionEncodingUTF16 = "utf-16"
	// textDocumentSyncFull asks the client for the whole text on every
	// change.
	textDocumentSyncFull = 1
)

type initializeParams struct {
	Capabilities          clientCapabilities `json:"capabilities"`
	InitializationOptions *struct {
		DefaultContext json.RawMessage `json:"defaultContext"`
		InlayTypeHints json.RawMessage `json:"inlayTypeHints"`
	} `json:"initializationOptions"`
}

type clientCapabilities struct {
	TextDocument struct {
		Rename struct {
			PrepareSupport          bool `json:"prepareSupport"`
			HonorsChangeAnnotations bool `json:"honorsChangeAnnotations"`
		} `json:"rename"`
		CodeAction struct {
			HonorsChangeAnnotations bool `json:"honorsChangeAnnotations"`
			DocumentationSupport    bool `json:"documentationSupport"`
		} `json:"codeAction"`
		Completion struct {
			CompletionItem struct {
				SnippetSupport      bool                  `json:"snippetSupport"`
				DocumentationFormat []analysis.MarkupKind `json:"documentationFormat"`
			} `json:"completionItem"`
		} `json:"completion"`
		InlineCompletion *inlineCompletionClientCapabilities `json:"inlineCompletion"`
		Hover            struct {
			ContentFormat []analysis.MarkupKind `json:"contentFormat"`
		} `json:"hover"`
		SignatureHelp struct {
			SignatureInformation struct {
				DocumentationFormat  []analysis.MarkupKind `json:"documentationFormat"`
				ParameterInformation struct {
					LabelOffsetSupport bool `json:"labelOffsetSupport"`
				} `json:"parameterInformation"`
				NoActiveParameterSupport bool `json:"noActiveParameterSupport"`
			} `json:"signatureInformation"`
		} `json:"signatureHelp"`
		PublishDiagnostics struct {
			RelatedInformation bool `json:"relatedInformation"`
		} `json:"publishDiagnostics"`
		DocumentSymbol struct {
			HierarchicalDocumentSymbolSupport bool `json:"hierarchicalDocumentSymbolSupport"`
		} `json:"documentSymbol"`
		RangeFormatting struct {
			RangesSupport bool `json:"rangesSupport"`
		} `json:"rangeFormatting"`
	} `json:"textDocument"`
	Workspace struct {
		SemanticTokens struct {
			RefreshSupport bool `json:"refreshSupport"`
		} `json:"semanticTokens"`
		InlayHint struct {
			RefreshSupport bool `json:"refreshSupport"`
		} `json:"inlayHint"`
		WorkspaceEdit struct {
			DocumentChanges         bool `json:"documentChanges"`
			SnippetEditSupport      bool `json:"snippetEditSupport"`
			ChangeAnnotationSupport *struct {
				GroupsOnLabel bool `json:"groupsOnLabel"`
			} `json:"changeAnnotationSupport"`
		} `json:"workspaceEdit"`
		TextDocumentContent *struct{} `json:"textDocumentContent"`
	} `json:"workspace"`
}

// clientSettings is what the client negotiated at initialize, already
// mapped onto the options of the analysis queries.
type clientSettings struct {
	completion       analysis.CompletionOptions
	inlineCompletion bool
	hover            analysis.HoverOptions
	signatureHelp    analysis.SignatureHelpOptions
	inlayHints       analysis.InlayHintOptions
	// noActiveParameter reports that the client reads a null
	// activeParameter as no parameter being active.
	noActiveParameter bool
	// relatedInformation reports that the client shows the related
	// locations of a diagnostic.
	relatedInformation bool
	// hierarchicalSymbols reports that the client reads a document's
	// outline as nested DocumentSymbol values.
	hierarchicalSymbols bool
	// rangesFormatting reports that the client can request formatting
	// several ranges together.
	rangesFormatting bool
	// prepareRename reports that the client can check targets before rename.
	prepareRename bool
	// Change annotations are negotiated separately for each edit-producing feature.
	annotateRename     bool
	annotateCodeAction bool
	// versionedEdits reports that the client applies the documentChanges of
	// a workspace edit, which name the document version they were computed
	// from.
	versionedEdits bool
	// snippetEdits reports that the client supports LSP 3.18 SnippetTextEdit.
	snippetEdits bool
	// textDocumentContent reports that the client can fetch generated documents.
	textDocumentContent bool
	// codeActionDocumentation reports that the client can show help for
	// code action kinds, advertised alongside the provider.
	codeActionDocumentation bool
}

func (session *session) negotiate(capabilities clientCapabilities) clientSettings {
	document := capabilities.TextDocument
	workspaceEdit := capabilities.Workspace.WorkspaceEdit
	annotatedEdits := workspaceEdit.DocumentChanges && workspaceEdit.ChangeAnnotationSupport != nil
	return clientSettings{
		completion: analysis.CompletionOptions{
			SnippetSupport:      document.Completion.CompletionItem.SnippetSupport,
			DocumentationFormat: preferredMarkup(document.Completion.CompletionItem.DocumentationFormat),
			MaxItems:            session.limits.MaxCompletionItems,
		},
		inlineCompletion: document.InlineCompletion != nil,
		hover:            analysis.HoverOptions{ContentFormat: preferredMarkup(document.Hover.ContentFormat)},
		signatureHelp: analysis.SignatureHelpOptions{
			DocumentationFormat: preferredMarkup(document.SignatureHelp.SignatureInformation.DocumentationFormat),
			LabelOffsetSupport:  document.SignatureHelp.SignatureInformation.ParameterInformation.LabelOffsetSupport,
		},
		noActiveParameter:  document.SignatureHelp.SignatureInformation.NoActiveParameterSupport,
		relatedInformation: document.PublishDiagnostics.RelatedInformation,
		rangesFormatting:   document.RangeFormatting.RangesSupport,

		hierarchicalSymbols:     document.DocumentSymbol.HierarchicalDocumentSymbolSupport,
		prepareRename:           document.Rename.PrepareSupport,
		annotateRename:          annotatedEdits && document.Rename.HonorsChangeAnnotations,
		annotateCodeAction:      annotatedEdits && document.CodeAction.HonorsChangeAnnotations,
		versionedEdits:          capabilities.Workspace.WorkspaceEdit.DocumentChanges,
		snippetEdits:            capabilities.Workspace.WorkspaceEdit.SnippetEditSupport,
		textDocumentContent:     capabilities.Workspace.TextDocumentContent != nil,
		codeActionDocumentation: document.CodeAction.DocumentationSupport,
	}
}

// preferredMarkup returns the first format of a client's preference list
// the server can produce. A client that names none gets plain text.
func preferredMarkup(preferences []analysis.MarkupKind) analysis.MarkupKind {
	for _, preference := range preferences {
		if preference == analysis.MarkupMarkdown || preference == analysis.MarkupPlainText {
			return preference
		}
	}
	return analysis.MarkupPlainText
}

type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

type initializeResult struct {
	Capabilities map[string]any `json:"capabilities"`
	ServerInfo   serverInfo     `json:"serverInfo"`
}

// ExperimentalCapabilities is capabilities.experimental.luascript of the
// initialize result.
type ExperimentalCapabilities struct {
	// Commit is the source revision of the build, as describe reports it.
	Commit string `json:"commit,omitempty"`
	// ProfileVersions and ContextVersions are the schema versions the
	// server accepts.
	ProfileVersions []int `json:"profileVersions"`
	ContextVersions []int `json:"contextVersions"`
	// SymbolReferencesProvider reports that the server answers
	// MethodSymbolReferences.
	SymbolReferencesProvider bool `json:"symbolReferencesProvider,omitempty"`
	// SymbolAtPositionProvider reports that the server answers
	// MethodSymbolAtPosition.
	SymbolAtPositionProvider bool `json:"symbolAtPositionProvider,omitempty"`
}

// initialize fixes the session's profile, default context and client
// settings. A failure leaves the session uninitialized.
func (session *session) initialize(params json.RawMessage) (*initializeResult, *ResponseError) {
	var decoded initializeParams
	if failure := decodeParams(params, &decoded); failure != nil {
		return nil, failure
	}
	server := session.server
	if server.profileError != nil {
		return nil, contractError("profile", server.profileError)
	}
	settings := session.negotiate(decoded.Capabilities)
	options := decoded.InitializationOptions
	if options != nil {
		switch string(options.InlayTypeHints) {
		case "", "false":
		case "true":
			settings.inlayHints.TypeHints = true
		default:
			return nil, invalidParams("initializationOptions.inlayTypeHints must be a boolean")
		}
	}
	defaultContext, err := server.profile.ValidateContext(analysis.EmptyDocumentContext())
	if err == nil && options != nil && options.DefaultContext != nil && string(options.DefaultContext) != string(nullJSON) {
		defaultContext, err = server.profile.LoadContext(options.DefaultContext)
	}
	if err != nil {
		return nil, contractError("context", fmt.Errorf("initializationOptions.defaultContext: %w", err))
	}
	session.mutex.Lock()
	session.defaultContext = defaultContext
	session.client = settings
	session.mutex.Unlock()
	workspace := decoded.Capabilities.Workspace
	session.refreshes = [2]refreshSlot{
		{method: "workspace/semanticTokens/refresh", enabled: workspace.SemanticTokens.RefreshSupport},
		{method: "workspace/inlayHint/refresh", enabled: workspace.InlayHint.RefreshSupport},
	}
	session.state = stateRunning

	capabilities := map[string]any{
		"positionEncoding": positionEncodingUTF16,
		"textDocumentSync": map[string]any{"openClose": true, "change": textDocumentSyncFull},
		"experimental": map[string]any{"luascript": ExperimentalCapabilities{
			Commit:          server.commit,
			ProfileVersions: analysis.SupportedProfileVersions(),
			ContextVersions: analysis.SupportedDocumentContextVersions(),
		}},
	}
	for _, feature := range server.features {
		if feature.advertise != nil {
			feature.advertise(capabilities)
		}
		if feature.advertiseForClient != nil {
			feature.advertiseForClient(capabilities, settings)
		}
	}
	return &initializeResult{
		Capabilities: capabilities,
		ServerInfo:   serverInfo{Name: server.name, Version: server.version},
	}, nil
}

// contractError is the failure of initialize for a profile or a default
// context the session cannot serve.
func contractError(document string, err error) *ResponseError {
	data := ContractErrorData{
		Document:        document,
		Reason:          err.Error(),
		ProfileVersions: slices.Clone(analysis.SupportedProfileVersions()),
		ContextVersions: slices.Clone(analysis.SupportedDocumentContextVersions()),
	}
	if invalid, ok := errors.AsType[*analysis.ValidationError](err); ok {
		data.Path, data.Reason = invalid.Path, invalid.Reason
	}
	return &ResponseError{
		Code: CodeInvalidParams,
		Message: fmt.Sprintf("invalid %s: %v (supported profile versions: %v, supported context versions: %v)",
			document, err, data.ProfileVersions, data.ContextVersions),
		Data: data,
	}
}

func (session *session) clientSettings() clientSettings {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	return session.client
}
