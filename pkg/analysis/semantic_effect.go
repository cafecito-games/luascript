package analysis

import (
	"context"
	"fmt"
	"slices"
	"strconv"
)

// effectOperation is one call of a host member that carries effect tags.
type effectOperation struct {
	call   *Node
	member *Member
}

// effectEdge is one call of a document function.
type effectEdge struct {
	call   *Node
	callee *Function
}

// effectSummary lists what the body of one function does itself, leaving
// out nested functions: its tagged calls and the document functions it
// calls, each in source order.
type effectSummary struct {
	operations []effectOperation
	edges      []effectEdge
}

// effectReach records that a restricted entry reaches a function, and the
// call that reached it first.
type effectReach struct {
	// entry indexes the view's module entries.
	entry int
	// caller and call are nil for the entry function itself.
	caller *Function
	call   *Node
}

// effectViolation is one tagged call a restricted entry reaches.
type effectViolation struct {
	entry     int
	function  *Function
	operation effectOperation
	effect    string
}

// effectPropagation is the outcome of following calls from every entry that
// forbids an effect.
type effectPropagation struct {
	// reached lists, per function, the restricted entries that reach it, in
	// entry order.
	reached    map[*Function][]effectReach
	violations []effectViolation
}

// EffectRestriction is one profile entry whose effect policy governs a
// function: the entry function itself, or a function the entry reaches
// through calls the view resolved.
type EffectRestriction struct {
	// Entry is the name of the profile entry.
	Entry string
	// Function is the document function bound to the entry.
	Function *Function
	// Effects are the effect tags the entry forbids, in the order the
	// profile declares them. It is never empty.
	Effects []string
	// Calls is the chain of call expressions that leads from the entry
	// function to the governed function: the first is in the entry function
	// and each next one is in the function the one before it calls. It is
	// the first shortest chain in source order, and empty for the entry
	// function itself.
	Calls []*Node
}

// ForbiddenEffect is one policy decision: calling a member has Effect, and
// the entry named Entry, which reaches the place asked about, forbids it.
type ForbiddenEffect struct {
	Entry  string
	Effect string
}

// collectEffectSummaries attributes every resolved call to the function
// whose body holds it. It walks the tree with its own stack, so its cost is
// linear in the source and independent of nesting.
func (view *SemanticView) collectEffectSummaries() map[*Function]*effectSummary {
	summaries := make(map[*Function]*effectSummary)
	view.visitOwnedCalls(context.Background(), func(function *Function, node *Node, record *callRecord) {
		summary := summaries[function]
		if summary == nil {
			summary = &effectSummary{}
			summaries[function] = summary
		}
		if record.function != nil {
			summary.edges = append(summary.edges, effectEdge{call: node, callee: record.function})
		}
		if record.member != nil && len(record.member.effects) > 0 {
			summary.operations = append(summary.operations, effectOperation{call: node, member: record.member})
		}
	})
	return summaries
}

// visitOwnedCalls walks the syntax in source order, making one visit to
// each analyzed call with its containing function.
func (view *SemanticView) visitOwnedCalls(ctx context.Context, visit func(*Function, *Node, *callRecord)) {
	type pendingNode struct {
		node     *Node
		function *Function
	}
	root := view.snapshot.root
	pending := []pendingNode{{node: root, function: view.functionByNode[root]}}
	cancellable := ctx.Done() != nil
	for len(pending) > 0 {
		if cancellable && ctx.Err() != nil {
			return
		}
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		node, function := current.node, current.function
		if record := view.calls[node]; record != nil && function != nil {
			visit(function, node, record)
		}
		inner := function
		if defined := view.functionByNode[node]; defined != nil {
			inner = defined
		}
		for index := len(node.children) - 1; index >= 0; index-- {
			child := node.children[index]
			owner := inner
			// What a function statement is assigned to is evaluated where
			// the statement is, not in the function it defines.
			if child.role == RoleTarget {
				owner = function
			}
			pending = append(pending, pendingNode{node: child, function: owner})
		}
	}
}

// propagateEffects follows resolved calls from every available entry that
// is bound to a function and forbids an effect. It records which functions
// each such entry reaches and which tagged calls in them the entry forbids.
//
// Only calls the view resolved are followed, so every recorded fact is
// proven: an unknown callee adds nothing. Each entry visits a function at
// most once, which bounds recursion and cycles, and the total work is
// bounded by SemanticOptions.MaxEffectSteps. When that runs out, what was
// recorded so far is kept and the limit is reported.
func (view *SemanticView) propagateEffects() {
	if view.calls == nil {
		return
	}
	var restricted []int
	for index, entry := range view.module.Entries {
		if entry.Status == EntryBound && entry.Function != nil && entry.Available && len(entry.Entry.ForbidEffects) > 0 {
			restricted = append(restricted, index)
		}
	}
	if len(restricted) == 0 {
		return
	}
	summaries := view.collectEffectSummaries()
	view.effects.reached = make(map[*Function][]effectReach)
	steps, maximum := 0, view.options.MaxEffectSteps
	spend := func() bool {
		if steps >= maximum {
			return false
		}
		steps++
		return true
	}
	exhausted := func() {
		view.limits = append(view.limits, LimitExceeded{Limit: LimitEffectSteps, Maximum: maximum})
	}
	for _, index := range restricted {
		entry := view.module.Entries[index]
		if !spend() {
			exhausted()
			return
		}
		visited := map[*Function]bool{entry.Function: true}
		view.effects.reached[entry.Function] = append(view.effects.reached[entry.Function], effectReach{entry: index})
		queue := []*Function{entry.Function}
		for len(queue) > 0 {
			function := queue[0]
			queue = queue[1:]
			summary := summaries[function]
			if summary == nil {
				continue
			}
			for _, operation := range summary.operations {
				if !spend() {
					exhausted()
					return
				}
				for _, effect := range operation.member.effects {
					if slices.Contains(entry.Entry.ForbidEffects, effect) {
						view.effects.violations = append(view.effects.violations, effectViolation{
							entry: index, function: function, operation: operation, effect: effect,
						})
					}
				}
			}
			for _, edge := range summary.edges {
				if !spend() {
					exhausted()
					return
				}
				if visited[edge.callee] {
					continue
				}
				if !spend() {
					exhausted()
					return
				}
				visited[edge.callee] = true
				view.effects.reached[edge.callee] = append(view.effects.reached[edge.callee],
					effectReach{entry: index, caller: function, call: edge.call})
				queue = append(queue, edge.callee)
			}
		}
	}
}

// effectCalls returns the chain of calls by which the entry at index
// reaches function, outermost first.
func (view *SemanticView) effectCalls(function *Function, index int) []*Node {
	var calls []*Node
	for function != nil {
		position := slices.IndexFunc(view.effects.reached[function], func(reach effectReach) bool {
			return reach.entry == index
		})
		if position < 0 {
			break
		}
		reach := view.effects.reached[function][position]
		if reach.call == nil {
			break
		}
		calls = append(calls, reach.call)
		function = reach.caller
	}
	slices.Reverse(calls)
	return calls
}

// EffectRestrictions returns the entries whose effect policy governs a
// function, in sorted entry order: every available entry that forbids at
// least one effect and either is bound to the function or reaches it
// through calls of document functions the view resolved, to any depth and
// through receiver aliases, function aliases and functions passed as
// arguments.
//
// It is empty for a function no such entry provably reaches, which includes
// the chunk, a function only an unrestricted entry calls, and a nested
// function that is defined but not called by a resolved call. An empty
// result is not proof that no restricted entry runs the function: a callee
// the view could not resolve is not followed, and when LimitEffectSteps is
// among Limits the list may be missing entries.
//
// A call written in the function of a member tagged with one of a listed
// restriction's Effects is reported as forbidden-effect for that entry.
func (view *SemanticView) EffectRestrictions(function *Function) []EffectRestriction {
	if function == nil {
		return nil
	}
	reached := view.effects.reached[function]
	if len(reached) == 0 {
		return nil
	}
	restrictions := make([]EffectRestriction, len(reached))
	for position, reach := range reached {
		entry := view.module.Entries[reach.entry]
		restrictions[position] = EffectRestriction{
			Entry:    entry.Name,
			Function: entry.Function,
			Effects:  slices.Clone(entry.Entry.ForbidEffects),
			Calls:    view.effectCalls(function, reach.entry),
		}
	}
	return restrictions
}

// EffectRestrictionsAt returns EffectRestrictions of the function whose
// body a cursor at the byte offset is in, or nil when offset is outside the
// source.
func (view *SemanticView) EffectRestrictionsAt(offset int) []EffectRestriction {
	return view.EffectRestrictions(view.FunctionAt(offset))
}

// ForbiddenEffects returns the policy decisions against calling member from
// function: one for each entry governing the function, as EffectRestrictions
// lists them, and each effect tag of the member that entry forbids. The
// order is by entry name, then the order the member declares its tags.
//
// An empty result means no restricted entry is known to forbid the call
// there, so the member may be offered. A nonempty result means a call of the
// member written in the function is reported as forbidden-effect once for
// each decision, so the member is not to be suggested. It returns nil when
// function or member is nil.
func (view *SemanticView) ForbiddenEffects(function *Function, member *Member) []ForbiddenEffect {
	if function == nil || member == nil || len(member.effects) == 0 {
		return nil
	}
	var forbidden []ForbiddenEffect
	for _, reach := range view.effects.reached[function] {
		entry := view.module.Entries[reach.entry]
		for _, effect := range member.effects {
			if slices.Contains(entry.Entry.ForbidEffects, effect) {
				forbidden = append(forbidden, ForbiddenEffect{Entry: entry.Name, Effect: effect})
			}
		}
	}
	return forbidden
}

// ForbiddenEffectsAt returns ForbiddenEffects for the function whose body a
// cursor at the byte offset is in, or nil when offset is outside the source.
func (view *SemanticView) ForbiddenEffectsAt(offset int, member *Member) []ForbiddenEffect {
	return view.ForbiddenEffects(view.FunctionAt(offset), member)
}

// calleeSpan returns the span of the name that makes a call: the method
// name of a colon call, the member name or key of a callee read from an
// object, otherwise the whole callee.
func (view *SemanticView) calleeSpan(call *Node) Span {
	if call.kind == NodeMethodCallExpression {
		if name := presentChild(call, RoleName); name != nil {
			return name.span
		}
		return call.span
	}
	callee := presentChild(call, RoleCallee)
	if callee == nil {
		return call.span
	}
	if access, ok := view.accesses[callee]; ok && access.nameNode != nil && !access.nameNode.Missing() {
		return access.nameNode.span
	}
	return callee.span
}

func describeFunction(function *Function) string {
	if function.name == "" {
		return "an anonymous function"
	}
	return strconv.Quote(function.name)
}

// effectDiagnostics reports every tagged call a restricted entry reaches as
// a forbidden-effect on the call, once per entry, call and forbidden tag.
// The related locations are the entry's definition and then each call on
// the way from the entry to the function holding the call.
func (view *SemanticView) effectDiagnostics() []Diagnostic {
	sourceMap := view.snapshot.sourceMap
	related := func(span Span, message string) DiagnosticRelated {
		protocolRange, err := sourceMap.SpanToRange(span)
		if err != nil {
			// Spans come from nodes of the same source, so this is
			// unreachable; the document start keeps the location valid.
			span, protocolRange = Span{}, Range{}
		}
		return DiagnosticRelated{Range: protocolRange, Span: span, Message: message}
	}
	var diagnostics []Diagnostic
	for _, violation := range view.effects.violations {
		entry := view.module.Entries[violation.entry]
		member := calleeName(violation.operation.member)
		quotedEntry, quotedEffect := strconv.Quote(entry.Name), strconv.Quote(violation.effect)
		diagnostic := newDiagnostic(sourceMap, view.calleeSpan(violation.operation.call), CodeForbiddenEffect,
			fmt.Sprintf("%s has the effect %s, which entry %s forbids", strconv.Quote(member), quotedEffect, quotedEntry),
			ForbiddenEffectData{Entry: entry.Name, Effect: violation.effect, Member: member})
		diagnostic.Related = append(diagnostic.Related, related(definitionNameSpan(entry.Definitions[0]),
			fmt.Sprintf("entry %s forbids the effect %s", quotedEntry, quotedEffect)))
		caller := entry.Function
		for _, call := range view.effectCalls(violation.function, violation.entry) {
			callee := view.calls[call].function
			diagnostic.Related = append(diagnostic.Related, related(view.calleeSpan(call),
				describeFunction(caller)+" calls "+describeFunction(callee)))
			caller = callee
		}
		diagnostics = append(diagnostics, diagnostic)
	}
	return diagnostics
}
