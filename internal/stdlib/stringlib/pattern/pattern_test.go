package pattern

import (
	"errors"
	"fmt"
	"strings"
	"testing"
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
			ptn:     "%e",
			invalid: true,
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
			ptn:     "[%e]",
			invalid: true,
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
