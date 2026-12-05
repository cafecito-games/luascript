package scanner

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/cafecito-games/luascript/internal/token"
)

type tok struct {
	tp        token.Type
	lit       string
	pos, l, c int
}

func (t tok) Token() *token.Token {
	line := t.l
	if line == 0 {
		line = 1
	}
	col := t.c
	if col == 0 {
		col = 1
	}
	return &token.Token{
		Type: t.tp,
		Lit:  []byte(t.lit),
		Pos:  token.Pos{Offset: t.pos, Line: line, Column: col},
	}
}

func tokenString(t *token.Token) string {
	return fmt.Sprintf("Type:%d, Lit:%q, Pos:%s", t.Type, t.Lit, t.Pos)
}

func TestScanner(t *testing.T) {
	tests := []struct {
		text string
		toks []tok
		err  string
	}{
		//
		// Tokens
		//
		{
			`hello there`,
			[]tok{
				{token.IDENT, "hello", 0, 1, 1},
				{token.IDENT, "there", 6, 1, 7},
				{token.EOF, "", 11, 1, 12},
			},
			"",
		},
		{
			`123.45 "abc" -0xff .5`,
			[]tok{
				{token.NUMDEC, "123.45", 0, 1, 1},
				{token.STRING, `"abc"`, 7, 1, 8},
				{token.SgMinus, "-", 13, 1, 14},
				{token.NUMHEX, "0xff", 14, 1, 15},
				{token.NUMDEC, ".5", 19, 1, 20},
				{token.EOF, "", 21, 1, 22},
			},
			"",
		},
		{
			"...,:<=}///[]>=~~====  --hi\n--[bye",
			[]tok{
				{token.SgEtc, "...", 0, 1, 1},
				{token.SgComma, ",", 3, 1, 4},
				{token.SgColon, ":", 4, 1, 5},
				{token.SgLessEqual, "<=", 5, 1, 6},
				{token.SgCloseBrace, "}", 7, 1, 8},
				{token.SgSlashSlash, "//", 8, 1, 9},
				{token.SgSlash, "/", 10, 1, 11},
				{token.SgOpenSquareBkt, "[", 11, 1, 12},
				{token.SgCloseSquareBkt, "]", 12, 1, 13},
				{token.SgGreaterEqual, ">=", 13, 1, 14},
				{token.SgTilde, "~", 15, 1, 16},
				{token.SgNotEqual, "~=", 16, 1, 17},
				{token.SgEqual, "==", 18, 1, 19},
				{token.SgAssign, "=", 20, 1, 21},
				{token.EOF, "", 34, 2, 7},
			},
			"",
		},
		{
			"a\r\nb\n\rc",
			[]tok{
				{token.IDENT, "a", 0, 1, 1},
				{token.IDENT, "b", 3, 2, 1},
				{token.IDENT, "c", 6, 3, 1},
			},
			"",
		},
		{
			`global x local y`,
			[]tok{
				{token.IDENT, "global", 0, 1, 1},
				{token.IDENT, "x", 7, 1, 8},
				{token.KwLocal, "local", 9, 1, 10},
				{token.IDENT, "y", 15, 1, 16},
				{token.EOF, "", 16, 1, 17},
			},
			"",
		},
		// Token errors
		{
			`abc?xyz`,
			[]tok{
				{token.IDENT, "abc", 0, 1, 1},
				{token.INVALID, "?", 3, 1, 4},
			},
			"illegal character",
		},
		// Number errors
		{
			"123zabc",
			[]tok{
				{token.NUMDEC, "123", 0, 1, 1},
				{token.INVALID, "z", 3, 1, 4},
			},
			"illegal character following number",
		},
		{
			"0x10abP(",
			[]tok{{token.INVALID, "0x10abP", 0, 1, 1}},
			"digit required after exponent",
		},
		//
		// Long brackets
		//
		{
			`if[[hello]"there]]`,
			[]tok{
				{token.KwIf, "if", 0, 1, 1},
				{token.LONGSTRING, `[[hello]"there]]`, 2, 1, 3},
			},
			"",
		},
		{
			"[==[xy\n\n]]===]==]123.34",
			[]tok{
				{token.LONGSTRING, "[==[xy\n\n]]===]==]", 0, 1, 1},
				{token.NUMDEC, "123.34", 17, 3, 10},
			},
			"",
		},
		{
			`1e3--[=[stuff--[[inner]] ]=]'"o"'`,
			[]tok{
				{token.NUMDEC, "1e3", 0, 1, 1},
				{token.STRING, `'"o"'`, 28, 1, 29},
			},
			"",
		},
		// Long bracket errors
		{
			`[==!!!`,
			[]tok{{token.INVALID, `[==!`, 0, 1, 1}},
			"expected opening long bracket",
		},
		{
			`   [===[foo]==]`,
			[]tok{{token.UNFINISHED, `[===[foo]==]`, 15, 1, 16}},
			"unfinished long string (starting at line 1)",
		},
		//
		// Short strings
		//
		{
			"'\\u{123a}\\xff\\\n\\''",
			[]tok{
				{token.STRING, "'\\u{123a}\\xff\\\n\\''", 0, 1, 1},
				{token.EOF, "", 18, 2, 4},
			},
			"",
		},
		{
			"'abc\\z\n  \r\\65x'",
			[]tok{
				{token.STRING, "'abc\\z\n  \r\\65x'", 0, 1, 1},
				{token.EOF, "", 15, 3, 6},
			},
			"",
		},
		// Short string errors
		{
			`"\x2w"`,
			[]tok{{token.INVALID, `"\x2`, 0, 1, 1}},
			`\x must be followed by 2 hex digits`,
		},
		{
			`'\uz`,
			[]tok{{token.INVALID, `'\uz`, 0, 1, 1}},
			`\u must be followed by '{'`,
		},
		{
			`'  \u{l}''`,
			[]tok{{token.INVALID, `'  \u{`, 0, 1, 1}},
			"at least 1 hex digit required",
		},
		{
			`"\u{1ef.}"`,
			[]tok{{token.INVALID, `"\u{1ef.`, 0, 1, 1}},
			`missing '}'`,
		},
		{
			"'hello\nthere'",
			[]tok{{token.INVALID, "'hello\n", 0, 1, 1}},
			"illegal new line in string literal",
		},
		{
			`"foo\"`,
			[]tok{{token.INVALID, `"foo\"`, 0, 1, 1}},
			"illegal <eof> in string literal",
		},
		{
			`"\o"`,
			[]tok{{token.INVALID, `"\o`, 0, 1, 1}},
			"illegal escaped character",
		},
	}
	for i, test := range tests {
		name := fmt.Sprintf("Test %d", i+1)
		t.Run(name, func(t *testing.T) {
			scanner := New("test", []byte(test.text))
			for j, ts := range test.toks {
				next := scanner.Scan()
				if next == nil {
					t.Fatalf("Token %d: scan returns nil", j+1)
				}
				if !reflect.DeepEqual(next, ts.Token()) {
					t.Fatalf("Token %d: expected <%s>, got <%s>", j+1, tokenString(ts.Token()), tokenString(next))
				}
			}
			if scanner.ErrorMsg() != test.err {
				t.Fatalf("Wrong error message: expected %q, got %q", test.err, scanner.ErrorMsg())
			}
		})
	}
}

func TestReservedGlobal(t *testing.T) {
	tests := []struct {
		name     string
		reserved bool
		wantType token.Type
	}{
		{"soft keyword (default)", false, token.IDENT},
		{"reserved keyword", true, token.KwGlobal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var opts []Option
			if tt.reserved {
				opts = append(opts, WithReservedGlobal())
			}
			s := New("test", []byte(`global x`), opts...)
			tok := s.Scan()
			if tok.Type != tt.wantType {
				t.Fatalf("expected token type %d, got %d", tt.wantType, tok.Type)
			}
		})
	}
}

func TestShortCommentStartingWithBracket(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []tok
	}{
		{
			name: "bracket followed by newline",
			src:  "--[\nreturn 42",
			want: []tok{
				{token.KwReturn, "return", 4, 2, 1},
				{token.NUMDEC, "42", 11, 2, 8},
				{token.EOF, "", 13, 2, 10},
			},
		},
		{
			name: "bracket equals followed by newline",
			src:  "--[==\nreturn 42",
			want: []tok{
				{token.KwReturn, "return", 6, 2, 1},
				{token.NUMDEC, "42", 13, 2, 8},
				{token.EOF, "", 15, 2, 10},
			},
		},
		{
			name: "bracket followed by crlf",
			src:  "--[\r\nreturn 42",
			want: []tok{
				{token.KwReturn, "return", 5, 2, 1},
				{token.NUMDEC, "42", 12, 2, 8},
				{token.EOF, "", 14, 2, 10},
			},
		},
		{
			name: "bracket at eof",
			src:  "--[",
			want: []tok{
				{token.EOF, "", 3, 1, 4},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := New("test", []byte(tt.src))
			for i, want := range tt.want {
				got := s.Scan()
				if got == nil {
					t.Fatalf("token %d: got nil", i)
				}
				if !reflect.DeepEqual(got, want.Token()) {
					t.Fatalf("token %d: expected <%s>, got <%s>", i, tokenString(want.Token()), tokenString(got))
				}
			}
		})
	}
}

func TestScannerTokenSlabNoAliasing(t *testing.T) {
	var src []byte
	const count = 200
	for i := range count {
		if i > 0 {
			src = append(src, ' ')
		}
		src = append(src, fmt.Sprintf("v%d", i)...)
	}
	s := New("test", src)
	tokens := make([]*token.Token, 0, count)
	for range count {
		tokens = append(tokens, s.Scan())
	}
	eof := s.Scan()
	if eof == nil || eof.Type != token.EOF {
		t.Fatalf("expected EOF, got %v", eof)
	}
	for i, got := range tokens {
		wantLit := fmt.Sprintf("v%d", i)
		if got.Type != token.IDENT || string(got.Lit) != wantLit {
			t.Fatalf("token %d corrupted: got type=%d lit=%q, want %q", i, got.Type, got.Lit, wantLit)
		}
	}
}

func TestScannerForNumberIgnoresLeadingWhitespace(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		wantType token.Type
		wantLit  string
		wantLine int
		wantCol  int
	}{
		{"spaces before int", "   42", token.NUMDEC, "42", 1, 4},
		{"tabs and negative float", "\t -3.5e2", token.NUMDEC, "-3.5e2", 1, 3},
		{"newline before hex", "\n  +0x1f", token.NUMHEX, "+0x1f", 2, 3},
		{"no leading space", "123", token.NUMDEC, "123", 1, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := New("num", []byte(tt.input), ForNumber())
			got := s.Scan()
			if got == nil {
				t.Fatal("expected token, got nil")
			}
			if got.Type != tt.wantType || string(got.Lit) != tt.wantLit || got.Line != tt.wantLine || got.Column != tt.wantCol {
				t.Fatalf("got (%v, %q, %d:%d), want (%v, %q, %d:%d)",
					got.Type, got.Lit, got.Line, got.Column,
					tt.wantType, tt.wantLit, tt.wantLine, tt.wantCol)
			}
		})
	}
}

func TestScannerASCIIAndUTF8LineColumns(t *testing.T) {
	src := "-- comment\n\rlocal s = \"café\\z  \n  ok\"\r\nreturn s"
	s := New("utf8", []byte(src))
	want := []struct {
		tp   token.Type
		lit  string
		line int
		col  int
	}{
		{token.KwLocal, "local", 2, 1},
		{token.IDENT, "s", 2, 7},
		{token.SgAssign, "=", 2, 9},
		{token.STRING, "\"café\\z  \n  ok\"", 2, 11},
		{token.KwReturn, "return", 4, 1},
		{token.IDENT, "s", 4, 8},
		{token.EOF, "", 4, 9},
	}
	for i, w := range want {
		got := s.Scan()
		if got == nil {
			t.Fatalf("token %d: got nil", i)
		}
		if got.Type != w.tp || string(got.Lit) != w.lit || got.Line != w.line || got.Column != w.col {
			t.Fatalf("token %d: got (%v, %q, %d:%d), want (%v, %q, %d:%d)",
				i, got.Type, got.Lit, got.Line, got.Column,
				w.tp, w.lit, w.line, w.col)
		}
	}
}

func TestUnfinishedLongBracketMessagesAndLine(t *testing.T) {
	tests := []struct {
		name     string
		src      string
		wantLine int
		wantMsg  string
	}{
		{
			name:     "unfinished long comment multiline",
			src:      "--[[\nx\n",
			wantLine: 3,
			wantMsg:  "unfinished long comment (starting at line 1)",
		},
		{
			name:     "unfinished long comment with equals",
			src:      "--[==[\n",
			wantLine: 2,
			wantMsg:  "unfinished long comment (starting at line 1)",
		},
		{
			name:     "unfinished long string multiline",
			src:      "return [[\n\n",
			wantLine: 3,
			wantMsg:  "unfinished long string (starting at line 1)",
		},
		{
			name:     "unfinished long string single line",
			src:      "[=[",
			wantLine: 1,
			wantMsg:  "unfinished long string (starting at line 1)",
		},
		{
			name:     "unfinished long string starting on line 2",
			src:      "local x = 1\nlocal s = [[\nabc\n",
			wantLine: 4,
			wantMsg:  "unfinished long string (starting at line 2)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := New("test", []byte(tt.src))
			var last *token.Token
			for {
				tok := s.Scan()
				if tok == nil {
					t.Fatal("scanner returned nil before UNFINISHED token")
				}
				last = tok
				if tok.Type == token.UNFINISHED || tok.Type == token.INVALID || tok.Type == token.EOF {
					break
				}
			}
			if last.Type != token.UNFINISHED {
				t.Fatalf("expected UNFINISHED token, got %v", last.Type)
			}
			if last.Line != tt.wantLine {
				t.Fatalf("line = %d, want %d", last.Line, tt.wantLine)
			}
			if s.ErrorMsg() != tt.wantMsg {
				t.Fatalf("ErrorMsg() = %q, want %q", s.ErrorMsg(), tt.wantMsg)
			}
		})
	}
}

func TestScannerNeverPanicsOnBytesAndPunctuationPairs(t *testing.T) {
	scanToTerminal := func(t *testing.T, input []byte) {
		t.Helper()
		s := New("fuzz", input)
		for steps := 0; steps < len(input)+8; steps++ {
			tok := s.Scan()
			if tok == nil {
				t.Fatalf("input %q: Scan returned nil before terminal token", input)
			}
			if tok.Type == token.EOF || tok.Type == token.INVALID || tok.Type == token.UNFINISHED {
				return
			}
		}
		t.Fatalf("input %q: scanner did not terminate", input)
	}

	for b := 0; b <= 0xff; b++ {
		scanToTerminal(t, []byte{byte(b)})
	}

	punct := []byte("-;(),|&+*%^#]{}=:.<>~/[\"'\\")
	for _, a := range punct {
		for _, b := range punct {
			scanToTerminal(t, []byte{a, b})
		}
	}

	// Verify emit(token.INVALID) turns into a normal error token instead of panicking.
	s := New("invalid-emit", []byte("?"))
	s.next()
	s.emit(token.INVALID)
	tok := s.Scan()
	if tok == nil || tok.Type != token.INVALID {
		t.Fatalf("expected INVALID token from emit(token.INVALID), got %v", tok)
	}
	if s.ErrorMsg() != "illegal character" {
		t.Fatalf("ErrorMsg() = %q, want %q", s.ErrorMsg(), "illegal character")
	}
}
