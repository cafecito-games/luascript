// Command lspcontributor is a language server for a host of its own. It
// serves the stock LuaScript analysis under a small host profile and adds
// one contributor with a host rule to each result an editor shows:
//
//   - a diagnostic for a string literal that spells the name of a declared
//     quest, where the host wants the symbol quests.<name>,
//   - a code action that replaces such a literal with the symbol,
//   - hover text with the value the analysis inferred for a name, and
//   - completion of the profile's entry names inside a comment, where the
//     stock completion offers nothing.
//
// It also advertises quick-fix help to supporting editors. The editor
// registers questscript.showHelp as a command that displays its string
// argument in a help panel.
//
// It imports only the public packages, which is all a host outside this
// module can import. Run it over stdio with:
//
//	go run ./examples/lspcontributor
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strconv"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/lsp"
)

// hostProfile declares the host API: a set of quests the editor fills in
// per document, and one entry that receives the player.
const hostProfile = `{
	"schema_version": 1,
	"symbol_sets": {"quests": {}},
	"globals": {"quests": {"type": {"set": "quests"}}},
	"types": {
		"Player": {"methods": {
			"start": {"params": [{"name": "quest", "type": {"symbol": "quests"}}], "returns": ["boolean"]}
		}}
	},
	"chunk": {
		"returns": "module",
		"entries": {"on_greet": {"params": [{"name": "player", "type": "Player"}], "returns": []}}
	}
}`

const (
	contributorName = "questbook"
	questSet        = "quests"
	// codeQuestLiteral is in the contributor's namespace, as the server
	// requires of every contributed code.
	codeQuestLiteral analysis.DiagnosticCode = contributorName + ".quest-literal"
)

const quickFixHelp = "Typo fixes replace one name when LuaScript has a suggestion. " +
	"Missing-hook fixes insert an empty definition with the declared parameters when the module has one top-level return of a table name and the hook is available and absent. " +
	"Both require a diagnostic that still matches the current text and document context."

// questLiteralData is the data of a quest-literal diagnostic.
type questLiteralData struct {
	Quest string `json:"quest"`
}

func main() {
	server, err := newServer()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := server.Serve(ctx, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newServer() (*lsp.Server, error) {
	profile, err := analysis.LoadProfile([]byte(hostProfile))
	if err != nil {
		return nil, err
	}
	return lsp.NewServer(lsp.Options{
		Name:         "questscript",
		Profile:      profile,
		Contributors: []lsp.Contributor{questbook()},
		CodeActionDocumentation: []lsp.CodeActionDocumentation{{
			Kind: lsp.CodeActionQuickFix,
			Command: lsp.Command{
				Title: "About LuaScript quick fixes", Command: "questscript.showHelp",
				Arguments: []any{quickFixHelp},
			},
		}},
		Log: os.Stderr,
	})
}

// questbook is the host's contributor. Its callbacks are pure functions of
// the document they are given, so they are safe to call concurrently, and
// they return at once, so they have no need to watch their context.
func questbook() lsp.Contributor {
	return lsp.Contributor{
		Name:        contributorName,
		Diagnostics: questLiterals,
		Completion:  entryNamesInComments,
		Hover:       inferredValue,
		CodeActions: useQuestSymbols,
	}
}

// questLiteral is a string literal that spells a declared quest.
type questLiteral struct {
	quest string
	span  analysis.Span
	at    analysis.Range
}

// findQuestLiterals reads the syntax view for string tokens and the context
// view for the quests the editor declared for this document.
func findQuestLiterals(document lsp.Document) ([]questLiteral, error) {
	quests, declared := document.View.Context().SetMembers(questSet)
	if !declared {
		return nil, nil
	}
	spellings := make(map[string]string, 2*len(quests))
	for _, quest := range quests {
		spellings[strconv.Quote(quest.Name)] = quest.Name
		spellings["'"+quest.Name+"'"] = quest.Name
	}
	syntax := document.View.Syntax()
	var found []questLiteral
	for _, token := range syntax.Tokens() {
		quest, spelled := spellings[token.Text]
		if token.Kind != analysis.TokenString || !spelled {
			continue
		}
		at, err := syntax.SourceMap().SpanToRange(token.Span)
		if err != nil {
			return nil, err
		}
		found = append(found, questLiteral{quest: quest, span: token.Span, at: at})
	}
	return found, nil
}

func questLiterals(_ context.Context, document lsp.Document) ([]analysis.Diagnostic, error) {
	literals, err := findQuestLiterals(document)
	if err != nil {
		return nil, err
	}
	diagnostics := make([]analysis.Diagnostic, len(literals))
	for index, literal := range literals {
		diagnostics[index] = analysis.Diagnostic{
			Range:    literal.at,
			Severity: analysis.SeverityInformation,
			Code:     codeQuestLiteral,
			Message:  fmt.Sprintf("this string names the quest %q: use %s.%s", literal.quest, questSet, literal.quest),
			Data:     questLiteralData{Quest: literal.quest},
		}
	}
	return diagnostics, nil
}

func useQuestSymbols(_ context.Context, request lsp.CodeActionRequest) ([]lsp.CodeAction, error) {
	literals, err := findQuestLiterals(request.Document)
	if err != nil {
		return nil, err
	}
	var actions []lsp.CodeAction
	for _, literal := range literals {
		if literal.span.End < request.Span.Start || literal.span.Start > request.Span.End {
			continue
		}
		action := lsp.CodeAction{
			Title:       fmt.Sprintf("Use %s.%s", questSet, literal.quest),
			Kind:        lsp.CodeActionQuickFix,
			IsPreferred: true,
			Edits:       []analysis.TextEdit{{Range: literal.at, NewText: questSet + "." + literal.quest}},
		}
		for _, diagnostic := range request.Diagnostics {
			if diagnostic.Code == codeQuestLiteral && diagnostic.Range == literal.at {
				action.Diagnostics = append(action.Diagnostics, diagnostic)
			}
		}
		actions = append(actions, action)
	}
	return actions, nil
}

// inferredValue reads the semantic view for the value of the name under the
// cursor.
func inferredValue(_ context.Context, request lsp.HoverRequest) (*analysis.Hover, error) {
	view := request.Document.View
	syntax := view.Syntax()
	index, found := syntax.TokenAt(request.Offset)
	if !found || syntax.Token(index).Kind != analysis.TokenIdentifier {
		return nil, nil
	}
	token := syntax.Token(index)
	value := view.ValueOf(syntax.NodeAt(token.Span.Start))
	if !value.Known() {
		return nil, nil
	}
	at, err := syntax.SourceMap().SpanToRange(token.Span)
	if err != nil {
		return nil, err
	}
	return &analysis.Hover{
		Contents: analysis.MarkupContent{Kind: request.Options.ContentFormat, Value: "Inferred value: " + value.String()},
		Range:    at,
	}, nil
}

// entryNamesInComments offers the entries of the profile where an author
// writes about them.
func entryNamesInComments(_ context.Context, request lsp.CompletionRequest) ([]analysis.CompletionItem, error) {
	view := request.Document.View
	if _, inside := view.Syntax().CommentAt(request.Offset); !inside {
		return nil, nil
	}
	var items []analysis.CompletionItem
	for _, entry := range view.Context().Profile().EntryNames() {
		items = append(items, analysis.CompletionItem{
			Label:            entry,
			Kind:             analysis.CompletionKindFunction,
			Detail:           "entry",
			InsertTextFormat: analysis.InsertTextPlain,
			TextEdit:         analysis.TextEdit{Range: request.Replace, NewText: entry},
		})
	}
	return items, nil
}
