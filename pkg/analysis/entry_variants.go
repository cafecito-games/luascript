package analysis

import (
	"slices"
	"strconv"
)

// MaxEntryVariantClauses limits the number of conjunctions per entry name
// in entry_variants. This bounds the pairwise checks for disjointness.
const MaxEntryVariantClauses = 64

func (entry Entry) clauses() AnyOf {
	if entry.AnyOf != nil {
		return entry.AnyOf
	}
	return AnyOf{entry.When}
}

func (validation *validator) variants(entries []Entry, path string) error {
	if len(entries) == 0 {
		return validation.fail(path, "must list at least one entry variant")
	}
	count := 0
	for index, entry := range entries {
		location := elementPath(path, index)
		if len(entry.When) == 0 && entry.AnyOf == nil {
			return validation.fail(location, "an entry variant requires a nonempty when or any_of")
		}
		count += len(entry.clauses())
		if count > MaxEntryVariantClauses {
			return validation.fail(location, "entry variants exceed "+strconv.Itoa(MaxEntryVariantClauses)+" condition clauses")
		}
		if err := validation.entry(entry, location); err != nil {
			return err
		}
		for previous, other := range entries[:index] {
			if entry.clauses().overlap(other.clauses()) {
				return validation.fail(location, "conditions overlap with "+elementPath(path, previous))
			}
		}
	}
	return nil
}

func (alternatives AnyOf) overlap(other AnyOf) bool {
	for _, left := range alternatives {
		for _, right := range other {
			if gatesOverlap(left, right) {
				return true
			}
		}
	}
	return false
}

// Two conjunctions can hold together unless a shared condition requires
// disjoint values. Distinct condition names are independent.
func gatesOverlap(left, right When) bool {
	for name, a := range left {
		if b, ok := right[name]; ok && !predicatesOverlap(a, b) {
			return false
		}
	}
	return true
}

func predicatesOverlap(a, b Predicate) bool {
	if a.Min != nil {
		a, b = b, a
	}
	if b.Min != nil {
		// Any two lower bounds on integers have a common value.
		return a.Min != nil || slices.ContainsFunc(a.In, func(value Scalar) bool {
			return b.Matches(value, true)
		})
	}
	// Index the shorter list to keep comparisons linear in the input.
	if len(a.In) > len(b.In) {
		a, b = b, a
	}
	values := make(map[Scalar]bool, len(a.In))
	for _, value := range a.In {
		values[value.normalized()] = true
	}
	for _, value := range b.In {
		if values[value.normalized()] {
			return true
		}
	}
	return false
}

// moduleEntries selects once for all inference passes. For a name without
// a matching variant only the gates survive, to explain unavailability.
func (validated *ValidatedContext) moduleEntries() []EntryBinding {
	chunk := validated.profile.profile.Chunk
	var bindings []EntryBinding
	for _, name := range validated.profile.EntryNames() {
		if entry, ok := chunk.Entries[name]; ok {
			bindings = append(bindings, EntryBinding{
				Name: name, Entry: entry, Available: validated.available(entry.When, entry.AnyOf),
			})
		} else {
			bindings = append(bindings, validated.selectVariant(name, chunk.EntryVariants[name]))
		}
	}
	return bindings
}

func (validated *ValidatedContext) selectVariant(name string, variants []Entry) EntryBinding {
	for _, variant := range variants {
		if validated.available(variant.When, variant.AnyOf) {
			return EntryBinding{Name: name, Entry: variant, Available: true}
		}
	}
	var gates AnyOf
	for _, variant := range variants {
		gates = append(gates, variant.clauses()...)
	}
	return EntryBinding{Name: name, Entry: Entry{AnyOf: gates}}
}

// A single entry still describes its signature when unavailable. Unmatched
// variants supply only the conditions needed to explain their absence.
func (binding EntryBinding) hasContract(chunk *Chunk) bool {
	return binding.Available || chunk.EntryVariants[binding.Name] == nil
}
