package analysis

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// MaxSuggestionNameLength is the longest name, in code points, that typo
// ranking considers. A longer name, or a longer candidate, gets and gives no
// suggestion, which bounds the work of one comparison.
const MaxSuggestionNameLength = 64

// NameMatch is one candidate ranked against a misspelled name.
type NameMatch struct {
	Name string
	// Distance is the number of single-character edits between the two
	// names: insertions, deletions, substitutions and swaps of two adjacent
	// characters. A difference in letter case alone is distance 0.
	Distance int
}

// RankNames returns the candidates close enough to name to be offered as a
// correction, best first. It is the one typo ranking of the package:
// diagnostics take the first match as their suggestion, and completion and
// code actions rank with the same order.
//
// The distance counts insertions, deletions, substitutions and swaps of two
// adjacent characters, ignoring letter case. A candidate is a poor match,
// and is left out, when its distance exceeds SuggestionThreshold of the
// shorter of the two names. Matches are ordered by distance, then by name,
// so the order never depends on the order of candidates. Duplicate
// candidates and name itself are ignored.
func RankNames(name string, candidates []string) []NameMatch {
	target := []rune(strings.ToLower(name))
	if len(target) == 0 || len(target) > MaxSuggestionNameLength {
		return nil
	}
	var matches []NameMatch
	seen := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		if candidate == name || candidate == "" || seen[candidate] {
			continue
		}
		seen[candidate] = true
		length := utf8.RuneCountInString(candidate)
		if length > MaxSuggestionNameLength {
			continue
		}
		threshold := SuggestionThreshold(min(len(target), length))
		if length-len(target) > threshold || len(target)-length > threshold {
			continue
		}
		distance := editDistance(target, []rune(strings.ToLower(candidate)))
		if distance > threshold {
			continue
		}
		matches = append(matches, NameMatch{Name: candidate, Distance: distance})
	}
	slices.SortFunc(matches, func(left, right NameMatch) int {
		if left.Distance != right.Distance {
			return left.Distance - right.Distance
		}
		return strings.Compare(left.Name, right.Name)
	})
	return matches
}

// SuggestName returns the best correction RankNames finds for name, or
// false when every candidate is a poor match.
func SuggestName(name string, candidates []string) (string, bool) {
	matches := RankNames(name, candidates)
	if len(matches) == 0 {
		return "", false
	}
	return matches[0].Name, true
}

// SuggestionThreshold returns the largest edit distance at which a name of
// length code points still counts as a typo of another: none for a single
// character, one edit up to four characters, two up to eight and three
// beyond. Short names get little room because one edit already changes most
// of them.
func SuggestionThreshold(length int) int {
	switch {
	case length <= 1:
		return 0
	case length <= 4:
		return 1
	case length <= 8:
		return 2
	default:
		return 3
	}
}

// editDistance is the optimal string alignment distance between two
// lowercase names: Levenshtein distance with a swap of two adjacent
// characters counted as one edit.
func editDistance(left, right []rune) int {
	previous := make([]int, len(right)+1)
	current := make([]int, len(right)+1)
	beforePrevious := make([]int, len(right)+1)
	for column := range previous {
		previous[column] = column
	}
	for row := 1; row <= len(left); row++ {
		current[0] = row
		for column := 1; column <= len(right); column++ {
			cost := 1
			if left[row-1] == right[column-1] {
				cost = 0
			}
			best := min(previous[column]+1, current[column-1]+1, previous[column-1]+cost)
			if row > 1 && column > 1 && left[row-1] == right[column-2] && left[row-2] == right[column-1] {
				best = min(best, beforePrevious[column-2]+1)
			}
			current[column] = best
		}
		beforePrevious, previous, current = previous, current, beforePrevious
	}
	return previous[len(right)]
}

// isIdentifierName reports whether name can be written as a Lua identifier,
// which is what makes it usable as a replacement for a misspelled one.
func isIdentifierName(name string) bool {
	for index, character := range name {
		switch {
		case character == '_' || (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z'):
		case index > 0 && character >= '0' && character <= '9':
		default:
			return false
		}
	}
	return name != ""
}
