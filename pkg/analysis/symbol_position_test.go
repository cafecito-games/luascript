package analysis

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSymbolAtPositionReturnsTheIdentityAndSpelling(t *testing.T) {
	context := exampleContext(t)
	for _, test := range []struct {
		name     string
		marked   string
		set      string
		label    string
		rangeOf  string
		declared bool
	}{
		{"dot", "return items.pe▮lt", "items", "pelt", "0:13-17 pelt", true},
		{"dot at end", "return items.pelt▮", "items", "pelt", "0:13-17 pelt", true},
		{"quoted", `return items["▮pelt"]`, "items", "pelt", "0:14-18 pelt", true},
		{"dot alias", "local stock = items\nreturn stock.pe▮lt", "items", "pelt", "1:13-17 pelt", true},
		{"quoted alias at end", "local stock = items\r\nreturn \"𝄞\", stock['pelt▮']", "items", "pelt", "1:20-24 pelt", true},
		{"same name in another set", "return quests.pe▮lt", "quests", "pelt", "0:14-18 pelt", false},
		{"missing", "return items.pel▮te", "items", "pelte", "0:13-18 pelte", false},
		{"constant", "return pages.end_▮conversation", "pages", "end_conversation", "0:13-29 end_conversation", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			view, offset := analyzeSource(t, context, test.marked)
			symbol, err := view.SymbolAtPosition(offset)
			require.NoError(t, err)
			require.NotNil(t, symbol)
			assert.Equal(t, test.set, symbol.Set)
			assert.Equal(t, test.label, symbol.Name)
			assert.Equal(t, test.declared, symbol.Declared)
			assert.Equal(t, []string{test.rangeOf}, rangeTexts(t, view, symbol.Range))
		})
	}
}

func TestSymbolAtPositionRequiresAProvenSymbolUse(t *testing.T) {
	context := exampleContext(t)
	for name, marked := range map[string]string{
		"local declaration":   "local pe▮lt = items.pelt; return pelt",
		"local read":          "local pelt = items.pelt; return pe▮lt",
		"set receiver":        "return it▮ems.pelt",
		"shadowed set":        "local items = {pelt = 1}; return items.pe▮lt",
		"non-set host field":  optionHook("return ctx.pla▮yer"),
		"ambiguous receiver":  "local stock = items; if condition then stock = quests end; return stock.pe▮lt",
		"comment":             "return items.pelt -- items.pe▮lt",
		"standalone string":   `return items.pelt, "pe▮lt"`,
		"variable key":        `local key = "pelt"; return items[ke▮y]`,
		"computed key":        `return items["pe▮" .. "lt"]`,
		"escaped key":         `return items["pe▮\x6ct"]`,
		"long string key":     `return items[ [[pe▮lt]] ]`,
		"opening delimiter":   `return items[▮"pelt"]`,
		"after closing quote": `return items["pelt"▮]`,
	} {
		t.Run(name, func(t *testing.T) {
			view, offset := analyzeSource(t, context, marked)
			symbol, err := view.SymbolAtPosition(offset)
			require.NoError(t, err)
			assert.Nil(t, symbol)
		})
	}
}

func TestSymbolAtPositionRejectsInvalidOffsets(t *testing.T) {
	const source = `return "𝄞", items.pelt`
	view, _ := analyzeSource(t, exampleContext(t), source)
	for offset, reason := range map[int]error{
		-1:                             ErrOffsetOutOfBounds,
		len(source) + 1:                ErrOffsetOutOfBounds,
		strings.Index(source, "𝄞") + 1: ErrOffsetInsideRune,
	} {
		symbol, err := view.SymbolAtPosition(offset)
		require.ErrorIs(t, err, reason)
		assert.Nil(t, symbol)
	}
}
