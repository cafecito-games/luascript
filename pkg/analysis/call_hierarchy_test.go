package analysis

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCallHierarchyKeepsShadowedFunctionsAndNestedCallersDistinct(t *testing.T) {
	view, cursor := analyzeSource(t, mustDefaultContext(t), `local function run() run() end
local alias = run
local function ho▮ok()
  local function run() alias() end
  run()
  alias()
  alias()
end
hook()`)
	ctx := context.Background()
	prepared, err := view.PrepareCallHierarchy(cursor, scriptURI)
	require.NoError(t, err)
	require.Len(t, prepared, 1)
	assert.Equal(t, "hook", prepared[0].Name)

	calls, err := view.OutgoingCalls(ctx, prepared[0].FunctionIndex, scriptURI)
	require.NoError(t, err)
	require.Len(t, calls, 2)
	inner, outer := calls[0].To, calls[1].To
	assert.Equal(t, "run", inner.Name)
	assert.Equal(t, "run", outer.Name)
	assert.NotEqual(t, inner.FunctionIndex, outer.FunctionIndex)
	assert.Equal(t, []string{"4:2-7 run()"}, rangeTexts(t, view, calls[0].FromRanges...))
	assert.Equal(t, []string{"5:2-9 alias()", "6:2-9 alias()"}, rangeTexts(t, view, calls[1].FromRanges...))

	callers, err := view.IncomingCalls(ctx, outer.FunctionIndex, scriptURI)
	require.NoError(t, err)
	require.Len(t, callers, 3)
	assert.Equal(t, outer, callers[0].From)
	assert.Equal(t, inner, callers[1].From)
	assert.Equal(t, prepared[0], callers[2].From)
	assert.Equal(t, []string{"0:21-26 run()"}, rangeTexts(t, view, callers[0].FromRanges...))
	assert.Equal(t, []string{"3:23-30 alias()"}, rangeTexts(t, view, callers[1].FromRanges...))
	assert.Equal(t, calls[1].FromRanges, callers[2].FromRanges)
}

func TestCallHierarchyFollowsMethodsAndMutualRecursion(t *testing.T) {
	view, cursor := analyzeSource(t, mustDefaultContext(t), `local methods = {}
function methods:one() return self:two() end
function methods:two() return self:one() end
local function hook() return methods:o▮ne() end
return hook()`)
	ctx := context.Background()
	prepared, err := view.PrepareCallHierarchy(cursor, scriptURI)
	require.NoError(t, err)
	require.Len(t, prepared, 1)
	one := prepared[0]
	assert.Equal(t, "methods:one", one.Name)
	assert.Equal(t, SymbolKindMethod, one.Kind)

	out, err := view.OutgoingCalls(ctx, one.FunctionIndex, scriptURI)
	require.NoError(t, err)
	require.Len(t, out, 1)
	two := out[0].To
	assert.Equal(t, "methods:two", two.Name)
	assert.Equal(t, []string{"1:30-40 self:two()"}, rangeTexts(t, view, out[0].FromRanges...))

	back, err := view.OutgoingCalls(ctx, two.FunctionIndex, scriptURI)
	require.NoError(t, err)
	require.Len(t, back, 1)
	assert.Equal(t, one, back[0].To)
	in, err := view.IncomingCalls(ctx, one.FunctionIndex, scriptURI)
	require.NoError(t, err)
	require.Len(t, in, 2)
	assert.Equal(t, two, in[0].From)
	assert.Equal(t, "hook", in[1].From.Name)
}

func TestCallHierarchyUsesDocumentSymbolNames(t *testing.T) {
	for _, test := range []struct {
		source, name string
	}{
		{`local first, se▮cond = function() end, function() end`, "second"},
		{`local fields = { r▮un = function() end }`, "run"},
		{`local fields = { ["r▮un"] = function() end }`, "run"},
		{`local fields = {} fields["r▮un"] = function() end`, `fields["run"]`},
		{`local fields = {} fields["run"] = function() end return fields["r▮un"]()`, `fields["run"]`},
	} {
		t.Run(test.source, func(t *testing.T) {
			view, cursor := analyzeSource(t, mustDefaultContext(t), test.source)
			prepared, err := view.PrepareCallHierarchy(cursor, scriptURI)
			require.NoError(t, err)
			require.Len(t, prepared, 1)
			symbols := view.DocumentSymbols()
			symbol := symbols[len(symbols)-1]
			assert.Equal(t, test.name, prepared[0].Name)
			assert.Equal(t, symbol.Name, prepared[0].Name)
			assert.Equal(t, symbol.Range, prepared[0].Range)
			assert.Equal(t, symbol.SelectionRange, prepared[0].SelectionRange)
			assert.Equal(t, symbol.Kind, prepared[0].Kind)
		})
	}
}

func TestCallHierarchyDoesNotInventTargets(t *testing.T) {
	for name, source := range map[string]string{
		"builtin": `pr▮int("hello")`,
		"host":    optionHook(`ctx.player.bag:ta▮ke(items.pelt, 1)`),
		"unknown": `mys▮tery()`,
		"anonymous": `local functions = {function() end}
local alias = functions[1]
al▮ias()`,
		"ambiguous": `local function left() end
local function right() end
return function(p)
  local f = p and left or right
  ▮f()
end`,
	} {
		t.Run(name, func(t *testing.T) {
			view, cursor := analyzeSource(t, exampleContext(t), source)
			prepared, err := view.PrepareCallHierarchy(cursor, scriptURI)
			require.NoError(t, err)
			assert.Nil(t, prepared)
		})
	}
}

func TestCallHierarchyRetainsAllSitesInSourceOrder(t *testing.T) {
	view, cursor := analyzeSource(t, mustDefaultContext(t), `local function f() end
local function factory() return f end
local function ho▮ok()
  factory()()
`+strings.Repeat("  f()\n", 1050)+"end")
	ctx := context.Background()
	prepared, err := view.PrepareCallHierarchy(cursor, scriptURI)
	require.NoError(t, err)
	require.Len(t, prepared, 1)
	calls, err := view.OutgoingCalls(ctx, prepared[0].FunctionIndex, scriptURI)
	require.NoError(t, err)
	require.Len(t, calls, 2)
	assert.Equal(t, "f", calls[0].To.Name)
	assert.Equal(t, "factory", calls[1].To.Name)
	require.Len(t, calls[0].FromRanges, 1051)
	assert.Equal(t, []string{"3:2-13 factory()()"}, rangeTexts(t, view, calls[0].FromRanges[0]))
	assert.Equal(t, []string{"3:2-11 factory()"}, rangeTexts(t, view, calls[1].FromRanges...))
	assert.Equal(t, []string{"1053:2-5 f()"}, rangeTexts(t, view, calls[0].FromRanges[1050]))
}

type cancelCallWalk struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (ctx *cancelCallWalk) Err() error {
	ctx.remaining--
	if ctx.remaining == 0 {
		ctx.cancel()
	}
	return ctx.Context.Err()
}

func TestCallHierarchyStopsDuringTraversalOnCancellation(t *testing.T) {
	view, cursor := analyzeSource(t, mustDefaultContext(t), `local function f() end
local function ho▮ok() f() end`)
	prepared, err := view.PrepareCallHierarchy(cursor, scriptURI)
	require.NoError(t, err)
	require.Len(t, prepared, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls, err := view.OutgoingCalls(&cancelCallWalk{Context: ctx, cancel: cancel, remaining: 4}, prepared[0].FunctionIndex, scriptURI)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, calls)
}

func BenchmarkOutgoingCallHierarchy(b *testing.B) {
	var source strings.Builder
	for index := range 300 {
		fmt.Fprintf(&source, "local function f%d() end\n", index)
	}
	source.WriteString("local function ho▮ok()\n")
	for index := range 300 {
		fmt.Fprintf(&source, "f%d() f%d()\n", index, index)
	}
	source.WriteString("end")
	view, cursor := analyzeSource(b, mustDefaultContext(b), source.String())
	prepared, err := view.PrepareCallHierarchy(cursor, scriptURI)
	require.NoError(b, err)
	require.Len(b, prepared, 1)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_, _ = view.OutgoingCalls(ctx, prepared[0].FunctionIndex, scriptURI)
	}
}
