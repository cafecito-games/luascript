package analysis

import "context"

// CallHierarchyItem describes a named function in the document. Its JSON
// encoding is the source-dependent part of the protocol's CallHierarchyItem.
type CallHierarchyItem struct {
	Name           string     `json:"name"`
	Kind           SymbolKind `json:"kind"`
	Detail         string     `json:"detail,omitempty"`
	URI            string     `json:"uri"`
	Range          Range      `json:"range"`
	SelectionRange Range      `json:"selectionRange"`

	// FunctionIndex identifies the declaration in this SemanticView only.
	FunctionIndex int `json:"-"`
}

// IncomingCall groups the ranges of the calls one function makes to the
// selected function. FromRanges are ranges in From's document.
type IncomingCall struct {
	From       CallHierarchyItem `json:"from"`
	FromRanges []Range           `json:"fromRanges"`
}

// OutgoingCall groups the ranges of the calls the selected function makes
// to one other function, including itself. FromRanges are in the caller.
type OutgoingCall struct {
	To         CallHierarchyItem `json:"to"`
	FromRanges []Range           `json:"fromRanges"`
}

// CallHierarchyItem returns the named declaration at functionIndex in this
// view, or nil for an invalid index, the chunk or an unnamed function.
func (view *SemanticView) CallHierarchyItem(functionIndex int, uri string) *CallHierarchyItem {
	if functionIndex <= 0 || functionIndex >= len(view.functions) {
		return nil
	}
	function := view.functions[functionIndex]
	symbol, named := view.functionSymbol(function)
	if !named {
		return nil
	}
	return &CallHierarchyItem{
		Name: symbol.Name, Kind: symbol.Kind, Detail: symbol.Detail, URI: uri,
		Range: symbol.Range, SelectionRange: symbol.SelectionRange, FunctionIndex: functionIndex,
	}
}

// PrepareCallHierarchy finds the named declaration touched by the cursor,
// or the named document function a call at the cursor resolves to. It
// returns at most one item, and nil if no such target is proven.
func (view *SemanticView) PrepareCallHierarchy(offset int, uri string) ([]CallHierarchyItem, error) {
	if err := view.checkCursor(offset); err != nil {
		return nil, err
	}
	function := view.hierarchyFunctionAt(offset)
	if function == nil {
		return nil, nil
	}
	item := view.CallHierarchyItem(function.index, uri)
	if item == nil {
		return nil, nil
	}
	return []CallHierarchyItem{*item}, nil
}

func (view *SemanticView) hierarchyFunctionAt(offset int) *Function {
	name, found := view.nameAt(offset, true)
	if !found {
		return nil
	}
	var child *Node
	for node := name; node != nil; child, node = node, node.parent {
		if call := view.calls[node]; call != nil {
			span := view.calleeSpan(node)
			if span.Start <= offset && offset <= span.End {
				return call.function
			}
		}
		function := view.functionByNode[node]
		if child != nil {
			if literal := hierarchyInitializer(node, child); literal != nil {
				function = view.functionByNode[literal]
			}
		}
		if function != nil {
			_, _, selection, _ := functionDeclaration(function)
			if selection != (Span{}) && selection.Start <= offset && offset <= selection.End {
				return function
			}
		}
	}
	return nil
}

// hierarchyInitializer matches a named declaration or assignment target to
// its corresponding direct initializer, the inverse of literalTarget.
func hierarchyInitializer(parent, child *Node) *Node {
	switch {
	case parent.kind == NodeTableField && (child.role == RoleName || child.role == RoleKey):
		return presentChild(parent, RoleValue)
	case parent.kind == NodeLocalStatement && child.role == RoleName,
		parent.kind == NodeAssignmentStatement && child.role == RoleTarget:
		position := 0
		for _, sibling := range parent.children {
			if sibling == child {
				break
			}
			if sibling.role == child.role {
				position++
			}
		}
		for _, sibling := range parent.children {
			if sibling.role == RoleValue {
				if position == 0 {
					return sibling
				}
				position--
			}
		}
	}
	return nil
}

// IncomingCalls returns the direct callers of a named function in this view.
// Groups are ordered by their first call site, and sites within each group
// are in source order. An unknown or unnamed function has no groups.
func (view *SemanticView) IncomingCalls(ctx context.Context, functionIndex int, uri string) ([]IncomingCall, error) {
	groups, err := view.callHierarchy(ctx, functionIndex, uri, true)
	if err != nil {
		return nil, err
	}
	result := make([]IncomingCall, len(groups))
	for index, group := range groups {
		result[index] = IncomingCall{From: group.item, FromRanges: group.ranges}
	}
	return result, nil
}

// OutgoingCalls returns the direct callees of a named function in this view.
// It orders the call sites as IncomingCalls does.
func (view *SemanticView) OutgoingCalls(ctx context.Context, functionIndex int, uri string) ([]OutgoingCall, error) {
	groups, err := view.callHierarchy(ctx, functionIndex, uri, false)
	if err != nil {
		return nil, err
	}
	result := make([]OutgoingCall, len(groups))
	for index, group := range groups {
		result[index] = OutgoingCall{To: group.item, FromRanges: group.ranges}
	}
	return result, nil
}

type callHierarchyGroup struct {
	item   CallHierarchyItem
	ranges []Range
}

func (view *SemanticView) callHierarchy(ctx context.Context, functionIndex int, uri string, incoming bool) ([]callHierarchyGroup, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if view.CallHierarchyItem(functionIndex, uri) == nil {
		return nil, nil
	}
	selected := view.functions[functionIndex]
	var groups []callHierarchyGroup
	byPeer := make(map[*Function]int)
	view.visitOwnedCalls(ctx, func(caller *Function, node *Node, call *callRecord) {
		root, peer := caller, call.function
		if incoming {
			root, peer = peer, root
		}
		if root != selected || peer == nil {
			return
		}
		index, known := byPeer[peer]
		if !known {
			item := view.CallHierarchyItem(peer.index, uri)
			if item == nil {
				byPeer[peer] = -1
				return
			}
			index = len(groups)
			byPeer[peer] = index
			groups = append(groups, callHierarchyGroup{item: *item})
		}
		if index >= 0 {
			groups[index].ranges = append(groups[index].ranges, view.rangeOf(node.span))
		}
	})
	return groups, ctx.Err()
}
