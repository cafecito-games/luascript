package pattern

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"unsafe"
)

func sameCaptures(exp, act []Capture) bool {
	if len(exp) != len(act) {
		return false
	}
	for i := range exp {
		if exp[i] != act[i] {
			return false
		}
	}
	return true
}

func TestPattern(t *testing.T) {
	tests := []struct {
		ptn, s   string
		captures []Capture
		invalid  bool
	}{
		{
			ptn:      "a*",
			s:        "aaabbb",
			captures: []Capture{{0, 3}},
		},
		{
			ptn:      "a*aaab",
			s:        "aaaaaaaaabcd",
			captures: []Capture{{0, 10}},
		},
		{
			ptn:      "%l+",
			s:        "xyzABC",
			captures: []Capture{{0, 3}},
		},
		{
			ptn:      "(a+)bb",
			s:        "aaabbb",
			captures: []Capture{{0, 5}, {0, 3}},
		},
		{
			ptn:      "x(%d+(%l+))(zzz)",
			s:        "x123abczzz",
			captures: []Capture{{0, 10}, {1, 7}, {4, 7}, {7, 10}},
		},
		{
			ptn:      "..z",
			s:        "xyxyz",
			captures: []Capture{{2, 5}},
		},
		{
			ptn:      "(..)-%1",
			s:        "ab-ba-ba",
			captures: []Capture{{3, 8}, {3, 5}},
		},
		{
			ptn:      "x%b()y",
			s:        "x(y(y)(y)y)y()y",
			captures: []Capture{{0, 12}},
		},
		{
			ptn:      "[abc]",
			s:        "uvwbzz",
			captures: []Capture{{3, 4}},
		},
		{
			ptn:      "%f[abc].*%f[^abc]",
			s:        "1234baac4321",
			captures: []Capture{{4, 8}},
		},
		{
			ptn:      "%d-123",
			s:        "456123123",
			captures: []Capture{{0, 6}},
		},
		{
			ptn:      "%d*123",
			s:        "456123123",
			captures: []Capture{{0, 9}},
		},
		{
			ptn:      "^abc",
			s:        "123abc",
			captures: nil,
		},
		{
			ptn:      "^a-$",
			s:        "aaaaa",
			captures: []Capture{{0, 5}},
		},
		{
			ptn:     "(xx%1)",
			invalid: true,
		},
		{
			ptn:      "$",
			s:        "abc",
			captures: []Capture{{3, 3}},
		},
		{
			ptn:      "%C+",
			s:        "abc123 xyz",
			captures: []Capture{{0, 10}},
		},
		{
			ptn:      "[]%d]+x?",
			s:        "xxx]22x456",
			captures: []Capture{{3, 7}},
		},
		{
			ptn:      "[0-][a-f]+$^",
			s:        "123--cafe$^ll",
			captures: []Capture{{4, 11}},
		},
		{
			ptn:     "(((((((((((((((((((((((((((((((((a)))))))))))))))))))))))))))))))))",
			invalid: true,
		},
		{
			ptn:     "(",
			invalid: true,
		},
		{
			ptn:     "aa)",
			invalid: true,
		},
		{
			ptn:     "aaa%",
			invalid: true,
		},
		{
			ptn:     "%b",
			invalid: true,
		},
		{
			ptn:     "%b<",
			invalid: true,
		},
		{
			ptn:     "%0",
			invalid: true,
		},
		{
			ptn:      "%e",
			s:        "e",
			captures: []Capture{{0, 1}},
		},
		{
			ptn:      "%[",
			s:        "[",
			captures: []Capture{{0, 1}},
		},
		{
			ptn:     "[%",
			invalid: true,
		},
		{
			ptn:      "[%e]",
			s:        "e",
			captures: []Capture{{0, 1}},
		},
		{
			ptn:     "[x",
			invalid: true,
		},
		{
			ptn:     "[x-",
			invalid: true,
		},
	}
	for i, test := range tests {
		t.Run(fmt.Sprintf("ptn_%d", i), func(t *testing.T) {
			ptn, err := New(test.ptn)
			if err != nil {
				if test.invalid {
					return
				}
				t.Fatal(err)
			}
			if test.invalid {
				t.Fatal("Expected to be invalid")
			}
			captures, _, err := ptn.MatchFromStart(test.s, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			if !sameCaptures(test.captures, captures) {
				t.Error("exp:", test.captures, "act:", captures)
				t.Fail()
			}
		})
	}
}

func TestInvertedByteRangeIsEmpty(t *testing.T) {
	pat, err := New("[z-a]")
	if err != nil {
		t.Fatal(err)
	}
	for _, subject := range []string{"a", "m", "z", "az"} {
		captures, _, matchErr := pat.MatchFromStart(subject, 0, 0)
		if matchErr != nil {
			t.Fatal(matchErr)
		}
		if len(captures) != 0 {
			t.Fatalf("[z-a] unexpectedly matched %q: %v", subject, captures)
		}
	}

	negPat, err := New("[^z-a]")
	if err != nil {
		t.Fatal(err)
	}
	captures, _, matchErr := negPat.MatchFromStart("a", 0, 0)
	if matchErr != nil {
		t.Fatal(matchErr)
	}
	if !sameCaptures([]Capture{{0, 1}}, captures) {
		t.Fatalf("[^z-a] expected match on 'a', got %v", captures)
	}
}

func TestFrontierRequiresBracket(t *testing.T) {
	for _, invalid := range []string{"%f", "%fa", "%f.", "%f%d"} {
		if _, err := New(invalid); err == nil {
			t.Errorf("expected error for frontier pattern %q", invalid)
		}
	}
	if _, err := New("%f[a-z]"); err != nil {
		t.Errorf("valid frontier pattern failed: %v", err)
	}
}

func TestMaxCapturesLimit(t *testing.T) {
	pat32Str := strings.Repeat("(a)", MaxCaptures)
	pat32, err := New(pat32Str)
	if err != nil {
		t.Fatalf("expected %d captures to compile, got %v", MaxCaptures, err)
	}
	subject := strings.Repeat("a", MaxCaptures)
	captures, _, matchErr := pat32.MatchFromStart(subject, 0, 0)
	if matchErr != nil {
		t.Fatal(matchErr)
	}
	if len(captures) != MaxCaptures+1 {
		t.Fatalf("expected %d captures, got %d", MaxCaptures+1, len(captures))
	}

	pat33Str := strings.Repeat("(a)", MaxCaptures+1)
	if _, err := New(pat33Str); !errors.Is(err, errTooManyCaptures) {
		t.Fatalf("expected errTooManyCaptures for %d captures, got %v", MaxCaptures+1, err)
	}
}

func TestOptionalBacktrackingAvoidsRedundantWork(t *testing.T) {
	pat, err := New(strings.Repeat("a?", 12) + "b")
	if err != nil {
		t.Fatal(err)
	}
	captures, used, matchErr := pat.MatchFromStart(strings.Repeat("a", 12), 0, 0)
	if matchErr != nil {
		t.Fatal(matchErr)
	}
	if len(captures) != 0 {
		t.Fatalf("expected no match, got %v", captures)
	}
	// With redundant 3^12 backtracking this took >10,000,000 steps;
	// 2^12 backtracking from all start positions stays well under 200,000.
	if used == 0 {
		t.Fatal("expected non-zero CPU accounting even when budget == 0")
	}
	if used > 200_000 {
		t.Fatalf("expected < 200,000 steps for 2^12 backtracking, got %d", used)
	}

	anchoredPat, err := New("^" + strings.Repeat("a?", 12) + "b")
	if err != nil {
		t.Fatal(err)
	}
	_, anchoredUsed, matchErr := anchoredPat.MatchFromStart(strings.Repeat("a", 12), 0, 0)
	if matchErr != nil {
		t.Fatal(matchErr)
	}
	if anchoredUsed > 80_000 {
		t.Fatalf("expected < 80,000 steps for anchored 2^12 backtracking, got %d", anchoredUsed)
	}
}

func TestMaxTrackbacksReturnsDistinctError(t *testing.T) {
	// Exceeds maxTrackbacks (1024) via non-greedy repetitions.
	pat, err := New(strings.Repeat("a-", 1100) + "b")
	if err != nil {
		t.Fatal(err)
	}
	subject := strings.Repeat("a", 1100)

	// With unlimited hard budget (budget == 0), must return errPatternTooComplex, NOT nil.
	captures, usedUnlimited, matchErr := pat.MatchFromStart(subject, 0, 0)
	if !errors.Is(matchErr, errPatternTooComplex) {
		t.Fatalf("budget=0: expected errPatternTooComplex, got captures=%v err=%v", captures, matchErr)
	}
	if usedUnlimited == 0 {
		t.Fatal("budget=0: expected non-zero used steps before trackback overflow")
	}

	// With generous hard budget, must return errPatternTooComplex, NOT exhaust budget.
	const generousBudget = 1_000_000
	captures, usedBounded, matchErr := pat.MatchFromStart(subject, 0, generousBudget)
	if !errors.Is(matchErr, errPatternTooComplex) {
		t.Fatalf("budget=%d: expected errPatternTooComplex, got captures=%v err=%v", generousBudget, captures, matchErr)
	}
	if usedBounded >= generousBudget {
		t.Fatalf("expected used (%d) < generousBudget (%d), not fake budget exhaustion", usedBounded, generousBudget)
	}
}

func TestUnanchoredCaretAndMemSize(t *testing.T) {
	anchored, err := New("^a")
	if err != nil {
		t.Fatal(err)
	}
	if !anchored.HasStartAnchor() {
		t.Fatal("expected New('^a') to have start anchor")
	}
	if anchored.MemSize() <= 0 {
		t.Fatalf("expected positive MemSize, got %d", anchored.MemSize())
	}

	unanchored, err := NewUnanchored("^a")
	if err != nil {
		t.Fatal(err)
	}
	if unanchored.HasStartAnchor() {
		t.Fatal("expected NewUnanchored('^a') not to have start anchor")
	}
	captures, _, matchErr := unanchored.Match("xx^ayy", 0, 0)
	if matchErr != nil {
		t.Fatal(matchErr)
	}
	if !sameCaptures([]Capture{{2, 4}}, captures) {
		t.Fatalf("expected literal '^a' match at [2,4), got %v", captures)
	}
}

func TestByteRangeExhaustive(t *testing.T) {
	for a := 0; a <= 255; a++ {
		for b := 0; b <= 255; b++ {
			got := byteRange(byte(a), byte(b))
			var want byteSet
			if a <= b {
				for v := a; v <= b; v++ {
					want.add(byte(v))
				}
			}
			if got != want {
				t.Fatalf("byteRange(%d, %d) = %x, want %x", a, b, got, want)
			}
		}
	}
}

func TestBracketClassRangeStartingWithClosingBracket(t *testing.T) {
	pat, err := New("[]-a]")
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range []string{"]", "^", "_", "`", "a"} {
		captures, _, matchErr := pat.MatchFromStart(ch, 0, 0)
		if matchErr != nil {
			t.Fatal(matchErr)
		}
		if !sameCaptures([]Capture{{0, 1}}, captures) {
			t.Fatalf("[]-a] failed to match %q", ch)
		}
	}
	if captures, _, _ := pat.MatchFromStart("b", 0, 0); len(captures) != 0 {
		t.Fatalf("[]-a] unexpectedly matched 'b': %v", captures)
	}
	if captures, _, _ := pat.MatchFromStart("-", 0, 0); len(captures) != 0 {
		t.Fatalf("[]-a] unexpectedly matched '-': %v", captures)
	}

	negPat, err := New("[^]-a]")
	if err != nil {
		t.Fatal(err)
	}
	if captures, _, _ := negPat.MatchFromStart("_", 0, 0); len(captures) != 0 {
		t.Fatalf("[^]-a] unexpectedly matched '_': %v", captures)
	}
	if captures, _, _ := negPat.MatchFromStart("b", 0, 0); !sameCaptures([]Capture{{0, 1}}, captures) {
		t.Fatalf("[^]-a] failed to match 'b': %v", captures)
	}

	literalDash, err := New("[]-]")
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range []string{"]", "-"} {
		if captures, _, _ := literalDash.MatchFromStart(ch, 0, 0); !sameCaptures([]Capture{{0, 1}}, captures) {
			t.Fatalf("[]-] failed to match %q", ch)
		}
	}
	if captures, _, _ := literalDash.MatchFromStart("a", 0, 0); len(captures) != 0 {
		t.Fatalf("[]-] unexpectedly matched 'a'")
	}

	if _, err := New("[^]"); err == nil {
		t.Fatal("expected error for unclosed bracket class [^]")
	}

	// Escaped closing bracket after a leading ']' range must not prematurely close the class.
	escapedBracket, err := New("[]-%]]")
	if err != nil {
		t.Fatal(err)
	}
	if captures, _, _ := escapedBracket.MatchFromStart("]", 0, 0); !sameCaptures([]Capture{{0, 1}}, captures) {
		t.Fatalf("[]-%%]] failed to match ']': %v", captures)
	}
	if captures, _, _ := escapedBracket.MatchFromStart("a", 0, 0); len(captures) != 0 {
		t.Fatalf("[]-%%]] unexpectedly matched 'a': %v", captures)
	}

	// Escaped '%' ending right before closing bracket after a range matches ']'.
	escapedPct, err := New("[a-%%]")
	if err != nil {
		t.Fatal(err)
	}
	if captures, _, _ := escapedPct.MatchFromStart("]", 0, 0); !sameCaptures([]Capture{{0, 1}}, captures) {
		t.Fatalf("[a-%%%%] failed to match ']': %v", captures)
	}

	// Bracket-class complexity limit counts class items rather than raw bytes.
	manyRanges, err := New("[" + strings.Repeat("a-z", 6667) + "]")
	if err != nil {
		t.Fatalf("unexpected error for 6667 ranges: %v", err)
	}
	if captures, _, _ := manyRanges.MatchFromStart("m", 0, 0); !sameCaptures([]Capture{{0, 1}}, captures) {
		t.Fatalf("6667-range class failed to match 'm': %v", captures)
	}
}

func TestNewWithMemoryIncrementalChargeAndReleaseOnError(t *testing.T) {
	var used, peak uint64
	var budget uint64 = 4096
	exceeded := errors.New("budget exceeded")

	requireBytes := func(n int) uint64 {
		if used+uint64(n) > budget {
			panic(exceeded)
		}
		used += uint64(n)
		if used > peak {
			peak = used
		}
		return uint64(n)
	}
	releaseMem := func(n uint64) {
		used -= n
	}

	// Syntax error releases all incrementally charged bytes.
	used, peak = 0, 0
	_, charged, err := NewWithMemory(strings.Repeat("a", 40)+"(", requireBytes, releaseMem)
	if err == nil {
		t.Fatal("expected syntax error")
	}
	if charged != 0 || used != 0 {
		t.Fatalf("expected all memory released on error, got charged=%d used=%d", charged, used)
	}

	// Oversized pattern stops before allocating past budget.
	used, peak = 0, 0
	var panicked any
	func() {
		defer func() { panicked = recover() }()
		_, _, _ = NewWithMemory(strings.Repeat("a", 1000), requireBytes, releaseMem)
	}()
	if panicked != exceeded {
		t.Fatalf("expected incremental budget panic, got %v (used=%d)", panicked, used)
	}
	if peak > budget {
		t.Fatalf("peak %d exceeded budget %d", peak, budget)
	}

	// Slice growth accounts for both old and new backing arrays during copy,
	// then releases the old backing array so steady-state charge equals pat.MemSize().
	headerBytes := uint64(unsafe.Sizeof(Pattern{}))
	itemBytes := uint64(unsafe.Sizeof(patternItem{}))
	budget = headerBytes + (2048+512)*itemBytes
	used, peak = 0, 0
	panicked = nil
	func() {
		defer func() { panicked = recover() }()
		_, _, _ = NewWithMemory(strings.Repeat("a", 1025), requireBytes, releaseMem)
	}()
	if panicked != exceeded {
		t.Fatalf("expected transient copy peak to exceed budget %d, got %v (peak=%d)", budget, panicked, peak)
	}

	budget = headerBytes + (1024+2048)*itemBytes
	used, peak = 0, 0
	pat, charged, err := NewWithMemory(strings.Repeat("a", 1025), requireBytes, releaseMem)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if charged != uint64(pat.MemSize()) || used != uint64(pat.MemSize()) {
		t.Fatalf("steady-state charge mismatch: charged=%d used=%d memSize=%d", charged, used, pat.MemSize())
	}
	if peak <= used {
		t.Fatalf("expected transient growth peak (%d) > steady-state (%d)", peak, used)
	}
}

func TestUnknownPatternClassesMatchLiterally(t *testing.T) {
	pat, err := New("%k")
	if err != nil {
		t.Fatalf("unexpected error for %%k: %v", err)
	}
	captures, _, err := pat.Match("k", 0, 0)
	if err != nil || len(captures) != 1 || captures[0] != (Capture{0, 1}) {
		t.Fatalf("expected %%k to match 'k', got captures=%v err=%v", captures, err)
	}

	multiPat, err := New("%k%y%q")
	if err != nil {
		t.Fatalf("unexpected error for %%k%%y%%q: %v", err)
	}
	captures, _, err = multiPat.Match("kyq", 0, 0)
	if err != nil || len(captures) != 1 || captures[0] != (Capture{0, 3}) {
		t.Fatalf("expected %%k%%y%%q to match 'kyq', got captures=%v err=%v", captures, err)
	}

	// %z must still match NUL only, not literal 'z'.
	zPat, err := New("%z")
	if err != nil {
		t.Fatalf("unexpected error for %%z: %v", err)
	}
	if captures, _, err := zPat.Match("z", 0, 0); err != nil || len(captures) != 0 {
		t.Fatalf("expected %%z not to match 'z', got captures=%v err=%v", captures, err)
	}
	if captures, _, err := zPat.Match("\x00", 0, 0); err != nil || len(captures) != 1 || captures[0] != (Capture{0, 1}) {
		t.Fatalf("expected %%z to match NUL, got captures=%v err=%v", captures, err)
	}

	// %0 must still return an invalid capture index error, and [%1] must still error.
	if _, err := New("%0"); err == nil {
		t.Fatal("expected %0 to error")
	}
	if _, err := New("[%1]"); err == nil {
		t.Fatal("expected [%1] to error")
	}
}

func TestMatchCapturelessAllocations(t *testing.T) {
	pat, err := New("%a+")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	allocs := testing.AllocsPerRun(100, func() {
		captures, _, matchErr := pat.Match("123 alpha beta", 0, 10_000)
		if matchErr != nil || len(captures) != 1 {
			t.Fatalf("unexpected match result: captures=%v err=%v", captures, matchErr)
		}
	})
	if allocs > 1 {
		t.Fatalf("expected at most 1 alloc per capture-less match, got %.1f", allocs)
	}

	noMatchAllocs := testing.AllocsPerRun(100, func() {
		captures, _, matchErr := pat.Match("1234567890", 0, 10_000)
		if matchErr != nil || len(captures) != 0 {
			t.Fatalf("unexpected no-match result: captures=%v err=%v", captures, matchErr)
		}
	})
	if noMatchAllocs > 0 {
		t.Fatalf("expected 0 allocs on no-match, got %.1f", noMatchAllocs)
	}
}

func BenchmarkMatchNoCapture(b *testing.B) {
	pat, err := New("%a+")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		captures, _, matchErr := pat.Match("123 alpha beta", 0, 10_000)
		if matchErr != nil || len(captures) != 1 {
			b.Fatalf("unexpected match result: captures=%v err=%v", captures, matchErr)
		}
	}
}

func TestByteSetMatchBudgetAndReplay(t *testing.T) {
	for _, tc := range []struct {
		pattern, subject string
		end              int
	}{
		{"%f[%a]%a+%d*", "item123", 7},
		{"a*ab", "aaaab", 5},
		{"[\x00\x40\x80\xff]+", "\x00\x40\x80\xff", 4},
		{"a?b-", "", 0},
	} {
		p, err := New(tc.pattern)
		if err != nil {
			t.Fatal(err)
		}
		want, cost, err := p.Match(tc.subject, 0, 0)
		if err != nil || len(want) != 1 || want[0] != (Capture{0, tc.end}) {
			t.Fatalf("%q: %v %v", tc.pattern, want, err)
		}
		for limit := uint64(1); limit <= cost; limit++ {
			got, used, err := p.Match(tc.subject, 0, limit)
			if err != nil || got != nil || used != limit {
				t.Fatalf("%q budget %d: %v %d %v", tc.pattern, limit, got, used, err)
			}
		}
		got, used, err := p.Match(tc.subject, 0, cost+1)
		if err != nil || !sameCaptures(got, want) || used != cost {
			t.Fatalf("%q replay: %v %d %v", tc.pattern, got, used, err)
		}
	}
}
