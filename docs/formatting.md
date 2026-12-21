# Formatting and structural editing

`pkg/analysis` formats Lua to one fixed style and answers the structural
editor queries: folding ranges, selection ranges, parameter name hints, and the
edits that follow a typed line break. `luascript lsp` serves them, and the
`folding-ranges`, `selection-ranges`, `inlay-hints`, `format`, `format-range`,
`format-ranges`, and `format-on-type` subcommands print the same results.

Every one of them returns values or text edits. Nothing is written: applying an
edit is the editor's or the caller's job.

## The style

The style has no configuration beyond the indentation unit the editor asks for:
one tab a level, or 1 to 16 spaces a level (`FormatOptions{InsertSpaces,
TabSize}`, the `insertSpaces` and `tabSize` of the protocol's
`FormattingOptions`). There is no style file, no per-project setting, and no
external formatter.

Formatting changes only the spaces and tabs between tokens. Every token, every
comment, and every line break stays byte for byte what it was, and no token
moves to another line. The formatted text therefore compiles to the same code
with the same line numbers.

**Indentation.** A line that starts with a token or a comment is indented by
one unit for each open block (`function`, `then`, `else`, `do`, and `repeat`
bodies) and each open bracket (`(`, `[`, `{`).

- A line that starts with what closes one (`end`, `else`, `elseif`, `until`,
  `)`, `]`, `}`) is indented one unit less than the lines inside it.
- A block always indents its statements. A bracket followed on its line by
  another bracket or by a block gives its unit to that one, so the body of
  `call(function()` and of `call({` is one level deep, and `end)` and `})`
  close both. If the later one closes on the same line, as in
  `call(first(1),`, the bracket has its unit back for the lines that follow.
- A line that continues a statement begun on an earlier line, outside any
  bracket, is indented one unit more than that statement.
- A comment on a line of its own is indented like the next line of code, unless
  that line closes a block or bracket. Then it is indented like the code before
  it.

**Spacing inside a line.** Two tokens with only spaces or tabs between them are
set one space apart, with these exceptions, where no space is left:

- after `(`, `[`, `{` and before `)`, `]`, `}`, `,`, `;`
- around the `.` and `:` of a member or method
- before the `(` of a call or a parameter list and before the `[` of an index
- after a unary `-`, `#`, or `~` (`not` keeps its space)
- inside `::label::` and `<const>`, and between `...` and the name of a named
  vararg parameter

A space is kept wherever two tokens would otherwise read as one, as in `- -x`.

**Line ends.** Whitespace at the end of a line is removed, and a line of only
whitespace becomes empty.

**Never changed.** The inside of a comment or a string, including the trailing
whitespace of a line comment and every line of a long string or long comment;
the space between a token and a comment on the same line, so aligned trailing
comments stay aligned; blank lines; each line's own ending (`\n`, `\r\n`, or
`\r`); and whether the text ends with a line break. Whitespace between a `\r`
and a `\n` that are two separate line breaks also stays, because without it
they would read as one.

```lua
-- before
local rewards = {first=1,second = 2}
function npc.on_option_chosen( ctx,option )
if option==options.hand_over and
not ( rewards.first<0 ) then
ctx.player.bag:take( items.pelt , -rewards.first )
end
end
```

```lua
-- after, with tabs
local rewards = {first = 1, second = 2}
function npc.on_option_chosen(ctx, option)
	if option == options.hand_over and
		not (rewards.first < 0) then
		ctx.player.bag:take(items.pelt, -rewards.first)
	end
end
```

### When formatting returns nothing

- **Incomplete source.** A document with missing or unexpected syntax gets no
  edits (`[]`). Where the parser had to recover, the structure is a guess, and
  so would its layout be.
- **A failed check.** The edits are applied to a copy and scanned again. If the
  result does not hold the same tokens, comments, and number of lines as the
  original, the edits are withheld. The rules above rule this out; it is checked all the same.
- **Formatted text.** Formatting is idempotent: formatting the formatted text
  returns no edits.

A format that would grow the text over the active source limit fails and names
the limit instead of returning part of the edits: `*analysis.SourceTooLargeError`
in Go, `RequestFailed` with `{"limit":"source-bytes","maximum":N}` from the
server, and exit code 2 from the command line. Options outside the ranges above
are rejected as invalid.

## Formatting selections

`FormatRange` returns the edits of `Format` on the lines a range touches.
`FormatRanges` produces one layout and returns the edits on the union of the
selected lines in source order. Overlapping, repeated, or reordered
selections return the same edits. A nonempty range ending at the start of
a line excludes that line. A zero-width range selects its own line, and
an empty list returns `[]`.

The Go query takes up to 1,024 byte spans. On the command line, use
`format-ranges --offsets 12,24,38,38 hook.lua` for two ranges. The second is
a caret at byte 38. Offsets are zero-based UTF-8 bytes in start,end pairs,
and omitting `--offsets` or passing `--offsets=` selects no lines.

LSP clients can advertise `textDocument.rangeFormatting.rangesSupport`
to receive `documentRangeFormattingProvider: {"rangesSupport":true}`.
The `textDocument/rangesFormatting` request takes `textDocument`, an array
of UTF-16 `ranges`, and the same `options` as single-range formatting.
Clients without this capability continue to receive the Boolean range
formatting provider and can use `textDocument/rangeFormatting`.

Invalid ranges, missing or null LSP range arrays, and lists over 1,024
ranges fail the entire request. The formatter checks the source size limit
against the combined edits.

## Edits after a line break

`FormatOnType` acts on one typed character, the line feed
(`documentOnTypeFormattingProvider.firstTriggerCharacter` is `"\n"`). With the
cursor on the new line it returns up to two edits.

**Indentation.** The whitespace before the cursor is replaced by the
indentation `Format` would give that line. On an empty line that is the level
of a statement typed there, or one more where the syntax before the cursor
still expects an operand, as after `local total =`.

**A missing `end`.** The line below the cursor gets an `end`, indented like the
line its statement starts on, when all of this holds:

- The last token before the cursor is on the line above and is the `then` of an
  `if` or `elseif`, the `do` of a `do`, `while`, or `for`, or the `)` that
  closes a function's parameter list.
- Only whitespace surrounds the cursor on its line.
- The statement or function has no `end`: it runs to the end of the source, or
  the `end` that closes it is indented differently from the line it starts on
  while a construct around it has none. That is how a block typed into another
  borrows the outer block's `end`.
- The document scans: no unfinished string or comment, no stray character, and
  no syntax nested past the depth limit.
- The edited text, parsed again, has exactly one construct fewer without its
  `end`, no more recoveries, no more unexpected text than before, and exactly
  one line more. An `end` that would be a duplicate fails this check and is not
  inserted.

**Nothing is returned** for any other typed text, on the first line, when
anything but whitespace precedes the cursor on its line, and inside a comment
or a string, where a line break only continues the comment or string. `repeat`
is closed by `until` and gets no insertion.

## Folding, selection, and hints

- **Folding ranges** (`SyntaxSnapshot.FoldingRanges`) cover a block body down
  to the line before the keyword that closes it, a table constructor, a parenthesized
  argument list, a long string or long comment that spans lines, and a run
  of two or more lines that hold only line comments (kind `comment`). A
  construct the source never closes does not fold, and neither does a body
  that stops at a keyword of another construct, such as `until` after `do`. One range starts on a line:
  the longest.
- **Selection ranges** (`SyntaxSnapshot.SelectionRanges`) return, for each of up
  to 1024 offsets, the chain of ranges around it from the token or comment
  outward through every enclosing syntax node to the whole document. Each
  parent strictly contains its child. A position whose chain is deeper than
  128 ranges, which takes a very long chain of operators, fails the request
  and names the limit (`*analysis.SelectionTooDeepError`, `RequestFailed` with
  `{"limit":"selection-range-depth","maximum":128}` from the server). A chain
  is never shortened.
- **Parameter hints** (`SemanticView.InlayHints`) label the arguments of a call
  in a range with the name of the parameter each one binds, as `name:`, for a
  host callable, a builtin, or a function of the document. The receiver of a
  method call is implicit and gets no hint, so `bag:take(items.pelt, 1)` labels
  `item:` and `count:` only. An argument that is a variable or member with the
  parameter's own name gets no hint, and neither does an argument of a call
  whose callee the analysis cannot resolve. A named variadic parameter
  such as `...extras` labels only its first argument. A bare `...` gets no hint.
- **Type hints** add labels such as `: Bag` or `: optional(Bag)` after local
  names whose declaration values have named host object types. This covers
  member reads, aliased objects and typed call results, including separate
  results in a multi-name declaration. The query skips reassigned locals,
  missing names, parameters, primitives, unions and unresolved values.
  Both kinds of hint are returned in source order. The half-open range
  applies to the insertion point of each hint.

Inlay queries show parameter names by default. To add type hints, use
`SemanticView.InlayHintsWithOptions` with `InlayHintOptions{TypeHints: true}`,
pass `inlayTypeHints: true` in the headless query arguments, or run
`luascript inlay-hints --type-hints`. A language server client can set
`"inlayTypeHints": true` in `initialize.initializationOptions` for its
session. The setting is a boolean and defaults to false.

A document over the active source limit is never analyzed. The server answers
`null` to all six requests for it, and the command line reports the limit.
