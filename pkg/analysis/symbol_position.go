package analysis

// SymbolAtPositionResult identifies a host symbol use in the source.
// Range is the UTF-16 range of the spelling, excluding quotes around a key.
// Declared reports whether the active profile or context declares the name
// in Set.
type SymbolAtPositionResult struct {
	Set      string `json:"set"`
	Name     string `json:"name"`
	Range    Range  `json:"range"`
	Declared bool   `json:"declared"`
}

// SymbolAtPosition returns the symbol at a zero-based byte offset, using
// the same receiver and name resolution as References and DocumentHighlights.
// The cursor can touch an identifier or the spelling of a plain quoted key,
// including the end of the spelling. An unknown label on a known set still
// has an identity. A cursor without a resolved symbol identity returns nil,
// which encodes as null.
//
// It fails for an offset outside the source or inside a UTF-8 sequence.
func (view *SemanticView) SymbolAtPosition(offset int) (*SymbolAtPositionResult, error) {
	if err := view.checkCursor(offset); err != nil {
		return nil, err
	}
	node, found := view.nameAt(offset, true)
	if !found {
		return nil, nil
	}
	identity, span, ok := view.symbolOfName(node, offset)
	if !ok {
		return nil, nil
	}
	return &SymbolAtPositionResult{
		Set:      identity.set,
		Name:     identity.name,
		Range:    view.rangeOf(span),
		Declared: view.accesses[node.parent].status == MemberResolved,
	}, nil
}
