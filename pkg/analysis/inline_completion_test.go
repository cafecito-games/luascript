package analysis

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInlineCompletionExtendsAHostCall(t *testing.T) {
	view, offset := analyzeSource(t, exampleContext(t), optionHook("ctx.player.bag:ta▮ke"))
	options := InlineCompletionOptions{TriggerKind: InlineCompletionAutomatic}
	items, err := view.InlineCompletion(offset, options)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, InlineCompletionItem{
		Text: "take(${1:item}, ${2:count})", Format: InsertTextSnippet,
		Range: cursorRange(2, 15, 19),
	}, items[0])
}

func TestInlineCompletionAppliesPrefixAndSelectionBeforeLimits(t *testing.T) {
	context := contextWith(t, func(context *DocumentContext) {
		context.Symbols["items"] = append(context.Symbols["items"], Symbol{Name: "pelts"})
	})
	for _, test := range []struct {
		name   string
		marked string
		first  string
	}{
		{"two previews", "items.pe▮", "pelt"},
		{"one exact match and one preview", "items.pelt▮", "pelts"},
	} {
		t.Run(test.name, func(t *testing.T) {
			view, offset := analyzeSource(t, context, test.marked)
			options := InlineCompletionOptions{TriggerKind: InlineCompletionAutomatic, MaxItems: 1}
			items, err := view.InlineCompletion(offset, options)
			require.NoError(t, err)
			assert.Empty(t, items)
			options.TriggerKind = InlineCompletionInvoked
			items, err = view.InlineCompletion(offset, options)
			require.NoError(t, err)
			require.Len(t, items, 1)
			assert.Equal(t, test.first, items[0].Text)
		})
	}

	view, offset := analyzeSource(t, exampleContext(t), optionHook("local bag = ctx.player.bag\nbag:take(it▮"))
	items, err := view.InlineCompletion(offset, InlineCompletionOptions{TriggerKind: InlineCompletionInvoked, MaxItems: 1})
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "items.pelt", items[0].Text, "the expected label precedes other matching names")
}

func TestInlineCompletionOffersAvailableMissingHooks(t *testing.T) {
	const source = "local npc = {}\nfunction npc.▮\nreturn npc"
	available := contextWith(t, func(context *DocumentContext) {
		context.Conditions["kind"] = StringScalar("item")
	})
	_, offset := analyzeSource(t, available, source)
	options := InlineCompletionOptions{
		TriggerKind: InlineCompletionAutomatic,
		Selected:    &InlineCompletionSelection{Span: Span{Start: offset, End: offset}, Text: "on_notice"},
	}
	want := []InlineCompletionItem{{
		Text: "on_notice(ctx)\n\t$0\nend", Format: InsertTextSnippet,
		Range: cursorRange(1, 13, 13),
	}}
	for _, context := range []*ValidatedContext{available, exampleContext(t)} {
		view, offset := analyzeSource(t, context, source)
		items, err := view.InlineCompletion(offset, options)
		require.NoError(t, err)
		assert.Equal(t, want, items)
	}

	alreadyDefined := "local npc = {}\nfunction npc.on_notice(ctx) end\nfunction npc.▮\nreturn npc"
	view, offset := analyzeSource(t, available, alreadyDefined)
	items, err := view.InlineCompletion(offset, InlineCompletionOptions{TriggerKind: InlineCompletionInvoked})
	require.NoError(t, err)
	assert.Empty(t, items)
}

func TestInlineCompletionUsesExistingSuffixAndArguments(t *testing.T) {
	for _, test := range []struct {
		name   string
		marked string
		want   string
	}{
		{"parentheses", "ctx.player.bag:ta▮  (items.pelt, 1)", "take"},
		{"comment before parentheses", "ctx.player.bag:ta▮ --[[ kept ]] (items.pelt, 1)", "take"},
		{"table argument", "ctx.player.bag:ta▮ {}", "take"},
		{"string argument", "ctx.player.bag:ta▮ 'pelt'", "take"},
		{"parameter list", "function npc.on_no▮ --[[ kept ]] (ctx) end", "on_notice"},
		{"irreconcilable suffix", "ctx.player.bag:ta▮bad", ""},
		{"completed call", "ctx.player.bag:ta▮ke(items.pelt, 1)", ""},
		{"case mismatch", "ctx.player.bag:TA▮", ""},
		{"zero matches", "ctx.player.bag:other▮", ""},
		{"line comment", "-- ctx.player.bag:ta▮ke", ""},
		{"string", "local note = 'ctx.player.bag:ta▮ke'", ""},
		{"long string", "local note = [[ctx.player.bag:ta▮ke]]", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			view, offset := analyzeSource(t, exampleContext(t), optionHook(test.marked))
			items, err := view.InlineCompletion(offset, InlineCompletionOptions{TriggerKind: InlineCompletionInvoked})
			require.NoError(t, err)
			if test.want == "" {
				assert.Empty(t, items)
				return
			}
			require.Len(t, items, 1)
			assert.Equal(t, test.want, items[0].Text)
			assert.Equal(t, InsertTextPlain, items[0].Format)
		})
	}
}

func TestInlineCompletionRejectsMalformedOptionsAndIgnoresIncompatibleSelections(t *testing.T) {
	view, offset := analyzeSource(t, exampleContext(t), optionHook("local x = '🐺' ctx.player.bag:ta▮"))
	valid := Span{Start: offset - 2, End: offset}
	for _, trigger := range []InlineCompletionTriggerKind{0, 3, -1} {
		_, err := view.InlineCompletion(offset, InlineCompletionOptions{TriggerKind: trigger})
		require.ErrorIs(t, err, ErrInvalidQueryOptions)
	}
	for _, limit := range []int{-1, MaxCompletionItems + 1} {
		_, err := view.InlineCompletion(offset, InlineCompletionOptions{TriggerKind: InlineCompletionInvoked, MaxItems: limit})
		require.ErrorIs(t, err, ErrInvalidQueryOptions)
	}
	for _, test := range []struct {
		name string
		span Span
		err  error
	}{
		{"reversed", Span{Start: offset, End: offset - 1}, ErrInvalidSpan},
		{"multi-line", Span{End: offset}, ErrInvalidQueryOptions},
		{"outside source", Span{Start: -1, End: offset}, ErrOffsetOutOfBounds},
		{"inside UTF-8", Span{Start: offset - len("🐺' ctx.player.bag:ta") + 1, End: offset}, ErrOffsetInsideRune},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := view.InlineCompletion(offset, InlineCompletionOptions{
				TriggerKind: InlineCompletionInvoked,
				Selected:    &InlineCompletionSelection{Span: test.span, Text: "take"},
			})
			require.ErrorIs(t, err, test.err)
		})
	}
	for _, selection := range []InlineCompletionSelection{
		{Span: valid, Text: "talk"},
		{Span: valid, Text: "take(item, count)"},
		{Span: Span{Start: offset - 1, End: offset}, Text: "take"},
	} {
		items, err := view.InlineCompletion(offset, InlineCompletionOptions{TriggerKind: InlineCompletionInvoked, Selected: &selection})
		require.NoError(t, err)
		assert.Empty(t, items)
	}
	items, err := view.InlineCompletion(offset, InlineCompletionOptions{
		TriggerKind: InlineCompletionAutomatic,
		Selected:    &InlineCompletionSelection{Span: valid, Text: "take(item"},
	})
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, cursorRange(2, 30, 32), items[0].Range)
}

func TestInlineCallSnippetEscapesLiteralText(t *testing.T) {
	assert.Equal(t, `call\$(${1:with\\a\$\}sign}, ${2:...})`, inlineCallSnippet("call$", []string{`with\a$}sign`, "..."}))
}

func BenchmarkInlineCompletion(b *testing.B) {
	data, err := os.ReadFile("../../cmd/luascript/testdata/latency/v1/hook.lua")
	require.NoError(b, err)
	source := string(data)
	const prefix = "bag:take(items."
	offset := strings.LastIndex(source, prefix+"pelt, quota)") + len(prefix+"pe")
	require.Greater(b, offset, len(prefix+"pe"))
	// Leave a partial symbol and keep the published corpus at 16 KiB.
	source = source[:offset] + source[offset+2:] + "  "
	view, _ := analyzeSource(b, exampleContext(b), source)
	options := InlineCompletionOptions{TriggerKind: InlineCompletionAutomatic}
	want := InlineCompletionItem{Text: "pelt", Format: InsertTextPlain, Range: view.rangeOf(Span{Start: offset - 2, End: offset})}
	b.ReportAllocs()
	for b.Loop() {
		items, err := view.InlineCompletion(offset, options)
		if err != nil || len(items) != 1 || items[0] != want {
			b.Fatalf("got %v, %v", items, err)
		}
	}
}
