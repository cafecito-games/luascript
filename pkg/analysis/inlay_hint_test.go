package analysis

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInlayTypeHintsFollowStableLocalDeclarations(t *testing.T) {
	context := exampleContext(t)
	profile := context.Profile().Profile()
	player := profile.Types["Player"]
	quest := player.Methods["quest"]
	quest.Returns = []Type{{Optional: &Type{Name: "Quest"}}, {Name: "Bag"}}
	player.Methods["quest"] = quest
	player.Fields["choice"] = Field{Type: Type{Union: []Type{{Name: "Bag"}, {Name: "Quest"}}}}
	validated, err := ValidateProfile(profile)
	require.NoError(t, err)
	context, err = validated.ValidateContext(context.Context())
	require.NoError(t, err)

	source := optionHook(`local bag = ctx.player.bag
local quest, prize = ctx.player:quest(quests.hunt)
local alias = bag
local count, unknown, choice, symbol = 1, missing, ctx.player.choice, items.pelt
local changed = ctx.player.bag
local captured = ctx.player.bag
local function replace() captured = false end
do
  local bag = missing
  bag:take(items.pelt, 1)
  local quest = ctx.player.bag
end
changed = false
-- local comment = ctx.player.bag
bag:take(items.pelt, 1)
return pages.thanks`)
	view, _ := analyzeSource(t, context, source+"\nlocal")
	span := Span{End: len(view.Syntax().Source())}
	legacy, err := view.InlayHints(span)
	require.NoError(t, err)
	require.Len(t, legacy, 3)
	for _, hint := range legacy {
		assert.Equal(t, InlayHintParameter, hint.Kind)
	}
	found, err := view.InlayHintsWithOptions(span, InlayHintOptions{TypeHints: true})
	require.NoError(t, err)
	again, err := view.InlayHintsWithOptions(span, InlayHintOptions{TypeHints: true})
	require.NoError(t, err)
	assert.Equal(t, found, again)
	rendered := make([]string, 0, len(found))
	for _, hint := range found {
		assert.Equal(t, hint.Kind == InlayHintParameter, hint.PaddingRight)
		rendered = append(rendered, fmt.Sprintf("%d:%d %s", hint.Position.Line, hint.Position.Character, hint.Label))
	}
	assert.Equal(t, []string{
		"2:9 : Bag", "3:11 : optional(Quest)", "3:18 : Bag", "3:38 q:", "4:11 : Bag",
		"12:13 : Bag", "16:9 item:", "16:21 count:",
	}, rendered)
}

func TestInlayTypeHintUsesHalfOpenInsertionPositionAfterNonBMPText(t *testing.T) {
	source := strings.ReplaceAll(optionHook("local clef = \"𝄞\"; local bag <const> = ctx.player.bag"), "\n", "\r\n")
	view, _ := analyzeSource(t, exampleContext(t), source)
	insertion := strings.Index(source, "bag <const>")
	require.NotEqual(t, -1, insertion)
	insertion += len("bag")
	for _, test := range []struct {
		span Span
		want []InlayHint
	}{
		{Span{Start: insertion, End: insertion + 1}, []InlayHint{{Position: Position{Line: 2, Character: 28}, Label: ": Bag", Kind: InlayHintType}}},
		{Span{Start: insertion - 1, End: insertion}, []InlayHint{}},
		{Span{Start: insertion, End: insertion}, []InlayHint{}},
		{Span{Start: insertion + 1, End: len(source)}, []InlayHint{}},
	} {
		found, err := view.InlayHintsWithOptions(test.span, InlayHintOptions{TypeHints: true})
		require.NoError(t, err)
		assert.Equal(t, test.want, found, test.span)
	}
}
