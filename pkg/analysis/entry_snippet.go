package analysis

import "strings"

// EntrySnippet is text that defines a profile entry, with the format a
// client must insert it in.
type EntrySnippet struct {
	// Text is the definition. With InsertTextSnippet it holds one "$0" in
	// the body, where the cursor ends up. The body is indented with one tab
	// relative to the line the text is inserted on.
	Text   string
	Format InsertTextFormat
}

// snippetEscaper escapes the characters the snippet syntax gives meaning.
var snippetEscaper = strings.NewReplacer(`\`, `\\`, `$`, `\$`, `}`, `\}`)

// EntryDefinitionSnippet returns the text that completes "function module."
// into a definition of an entry: its name, the parameters the profile
// declares by name, an empty body and "end". With snippetSupport the body
// holds the final tab stop. Without it the same text is plain, which is the
// fallback for a client that does not insert snippets.
func EntryDefinitionSnippet(name string, entry Entry, snippetSupport bool) EntrySnippet {
	return entrySnippet(name, entry, snippetSupport)
}

// EntryFunctionSnippet returns a whole function statement that defines an
// entry on the table a script calls module, such as
// "function npc.on_notice(ctx)", a body and "end". It is the insertion of
// a quick fix for a missing entry, and ends as EntryDefinitionSnippet does.
func EntryFunctionSnippet(module, name string, entry Entry, snippetSupport bool) EntrySnippet {
	return entrySnippet("function "+module+"."+name, entry, snippetSupport)
}

func entrySnippet(head string, entry Entry, snippetSupport bool) EntrySnippet {
	definition := namedCallable(head, parameterNames(entry.Params)).label
	if snippetSupport {
		return EntrySnippet{Text: snippetEscaper.Replace(definition) + "\n\t$0\nend", Format: InsertTextSnippet}
	}
	return EntrySnippet{Text: definition + "\n\t\nend", Format: InsertTextPlain}
}

// MissingEntries returns the profile entries a script can still define: the
// entries that are available under the document's conditions and that the
// module table provably does not define, in name order. It is empty when no
// module table is identified, and it leaves out an entry whenever a write
// through a computed key may have defined it.
func (view *SemanticView) MissingEntries() []EntryBinding {
	return view.missingEntries(nil)
}

// missingEntries lists the available entries that nothing but the function
// statement except defines.
func (view *SemanticView) missingEntries(except *Node) []EntryBinding {
	table := view.module.Table
	if table == nil || table.dynamic {
		return nil
	}
	var missing []EntryBinding
	for _, entry := range view.Module().Entries {
		if !entry.Available {
			continue
		}
		defined := false
		for _, definition := range entry.Definitions {
			if definition != except {
				defined = true
				break
			}
		}
		if !defined {
			missing = append(missing, entry)
		}
	}
	return missing
}

// entryCandidates lists the entries that can be defined at the name of a
// function statement whose target is the member expression target. Only
// the module table takes entries.
func (request *completionRequest) entryCandidates(target *Node) []CompletionItem {
	view := request.view
	module := view.module.Table
	if module == nil || view.ValueOf(target.ChildWithRole(RoleObject)).table != module {
		return nil
	}
	// A statement that already has its parameter list keeps it: only the
	// name is replaced. Blank space and comments may separate the two.
	nameOnly := false
	snapshot := view.snapshot
	if parameters := target.parent.ChildWithRole(RoleParameters); parameters != nil && !parameters.Missing() {
		first, end := parameters.TokenRange()
		nameOnly = first < end && snapshot.Token(first).Text == "(" && snapshot.Token(first).Span.Start >= request.cursor.replace.End
	}
	var items []CompletionItem
	for _, entry := range view.missingEntries(target.parent) {
		item := plainItem(entry.Name, CompletionKindFunction)
		item.Detail = entryCallable(entry.Name, entry.Entry).label
		item.LabelDetails = labelDetails(bareParameterList(parameterNames(entry.Entry.Params)), "entry")
		if !nameOnly {
			snippet := EntryDefinitionSnippet(entry.Name, entry.Entry, request.snippets)
			item.TextEdit.NewText = snippet.Text
			item.InsertTextFormat = snippet.Format
			if request.inline != nil {
				request.inline.snippets[entry.Name] = EntryDefinitionSnippet(entry.Name, entry.Entry, true).Text
			}
		}
		items = append(items, item)
	}
	return items
}
