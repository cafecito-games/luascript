package luastrings

import "testing"

func TestQuote(t *testing.T) {
	type args struct {
		s     string
		quote byte
	}
	tests := []struct {
		name string
		args args
		want string
	}{
		{
			name: "single quoted",
			args: args{
				s:     `"hi" 'there'`,
				quote: '\'',
			},
			want: `'"hi" \'there\''`,
		},
		{
			name: "double quoted",
			args: args{
				s:     `"hi" 'there'`,
				quote: '"',
			},
			want: `"\"hi\" 'there'"`,
		},
		{
			name: "named escapes",
			args: args{
				s:     "\a\b\t\n\v\f\r",
				quote: '"',
			},
			want: `"\a\b\t\n\v\f\r"`,
		},
		{
			name: "ascii escapes",
			args: args{
				s:     "\x00\x01\x7f",
				quote: '"',
			},
			want: `"\0\1\127"`,
		},
		{
			name: "backslashes",
			args: args{
				s:     `\a\\b"`,
				quote: '"',
			},
			want: `"\\a\\\\b\""`,
		},
		{
			name: "decimal escape padded before digit",
			args: args{
				s:     "\x000\x012\x0e9\x01a",
				quote: '"',
			},
			want: `"\0000\0012\0149\1a"`,
		},
		{
			name: "high bytes escaped",
			args: args{
				s:     "\x80\xa1\xff\x800",
				quote: '"',
			},
			want: `"\128\161\255\1280"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Quote(tt.args.s, tt.args.quote)
			if got != tt.want {
				t.Errorf("Quote() = %v, want %v", got, tt.want)
			}
			if gotLen := QuotedLen(tt.args.s, tt.args.quote); gotLen != len(got) {
				t.Errorf("QuotedLen() = %d, want %d", gotLen, len(got))
			}
		})
	}
}

func TestQuoteAllBytes(t *testing.T) {
	for c := range 256 {
		single := string([]byte{byte(c)})
		got := Quote(single, '"')
		if len(got) < 3 {
			t.Errorf("Quote(%#x) = %q, too short", c, got)
		}
		if gotLen := QuotedLen(single, '"'); gotLen != len(got) {
			t.Errorf("QuotedLen(%#x) = %d, want %d", c, gotLen, len(got))
		}
		withDigit := single + "5"
		if gotLen := QuotedLen(withDigit, '"'); gotLen != len(Quote(withDigit, '"')) {
			t.Errorf("QuotedLen(%#x + '5') = %d, want %d", c, gotLen, len(Quote(withDigit, '"')))
		}
		for i := 1; i < len(got)-1; i++ {
			if got[i] < 0x20 || got[i] > 0x7e {
				t.Errorf("Quote(%#x) = %q contains non-printable-ASCII byte %#x", c, got, got[i])
			}
		}
	}
}
