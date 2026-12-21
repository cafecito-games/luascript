package analysis

import (
	"strings"
	"testing"
)

// Keep each document inside the server's default 16 KiB limit. Measure
// queries over an existing view, as a client does after diagnostics.
func BenchmarkEditorQueries(b *testing.B) {
	for _, test := range []struct{ name, source string }{
		{"numbers", "return {" + strings.Repeat("1,", 8000) + "}"},
		{"operators", "local x = 1; return x" + strings.Repeat("+x", 6000)},
	} {
		b.Run("semanticTokens/"+test.name, func(b *testing.B) {
			view, _ := analyzeSource(b, mustDefaultContext(b), test.source)
			b.ReportAllocs()
			for b.Loop() {
				view.SemanticTokens()
			}
		})
	}
	b.Run("inlayHints", func(b *testing.B) {
		source := "local function f(first, second) end " + strings.Repeat("f(1,2) ", 1800)
		view, _ := analyzeSource(b, mustDefaultContext(b), source)
		b.ReportAllocs()
		for b.Loop() {
			if _, err := view.InlayHints(Span{End: len(source)}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("format/comments", func(b *testing.B) {
		snapshot := mustParseSyntax(b, strings.Repeat("--\n", 5000)+"return 1")
		b.ReportAllocs()
		for b.Loop() {
			if _, err := snapshot.Format(tabs); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("format/overLimit", func(b *testing.B) {
		source := strings.Repeat("do\n", 150) + strings.Repeat("--\n", 4000) + strings.Repeat("end\n", 150)
		snapshot := mustParseSyntax(b, source)
		b.ReportAllocs()
		for b.Loop() {
			if _, err := snapshot.Format(FormatOptions{InsertSpaces: true, TabSize: MaxFormatTabSize}); err == nil {
				b.Fatal("expected a source limit error")
			}
		}
	})
}

func BenchmarkInlayHintsMixed(b *testing.B) {
	source := optionHook(strings.Repeat("do local stored = ctx.player.bag; stored:take(items.pelt, 1) end\n", 230))
	view, _ := analyzeSource(b, exampleContext(b), source)
	span, options := Span{End: len(source)}, InlayHintOptions{TypeHints: true}
	hints, err := view.InlayHintsWithOptions(span, options)
	if err != nil || len(hints) != 230*3 {
		b.Fatalf("got %d mixed hints: %v", len(hints), err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := view.InlayHintsWithOptions(span, options); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkNestedSelections(b *testing.B) {
	source := "--[[" + strings.Repeat("🎵", 3600) + "]] return " + strings.Repeat("x+", 120) + "x"
	snapshot := mustParseSyntax(b, source)
	offsets := make([]int, 64)
	for index := range offsets {
		offsets[index] = strings.IndexByte(source, 'x') + 2*index
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := snapshot.SelectionRanges(offsets); err != nil {
			b.Fatal(err)
		}
	}
}
