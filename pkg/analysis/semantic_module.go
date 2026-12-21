package analysis

import (
	"fmt"
	"maps"
	"slices"
)

// ModuleStatus reports how the table the chunk returns was identified.
type ModuleStatus int

const (
	// ModuleUnknown means the chunk returns a value the analysis cannot
	// identify, or inference stopped before it could tell.
	ModuleUnknown ModuleStatus = iota
	// ModuleResolved means every return of the chunk is complete and
	// returns the same document table.
	ModuleResolved
	// ModuleProvisional means the return is absent or incomplete and one
	// table is the only candidate. Conclusions that need the finished
	// module, such as a missing entry, are unsupported.
	ModuleProvisional
	// ModuleAmbiguous means several tables could be the module, so none is
	// chosen.
	ModuleAmbiguous
	// ModuleAbsent means the chunk has no complete return and no candidate
	// table.
	ModuleAbsent
	// ModuleNotTable means the chunk returns a known value that is not a
	// document table.
	ModuleNotTable
)

var moduleStatusNames = [...]string{
	ModuleUnknown:     "unknown",
	ModuleResolved:    "resolved",
	ModuleProvisional: "provisional",
	ModuleAmbiguous:   "ambiguous",
	ModuleAbsent:      "absent",
	ModuleNotTable:    "not-table",
}

func (status ModuleStatus) String() string {
	if status < 0 || int(status) >= len(moduleStatusNames) {
		return fmt.Sprintf("ModuleStatus(%d)", int(status))
	}
	return moduleStatusNames[status]
}

// EntryStatus reports how a declared entry is defined.
type EntryStatus int

const (
	// EntryUnknown means the entry is defined with a value the analysis
	// cannot identify, or the module accepts fields it cannot see.
	EntryUnknown EntryStatus = iota
	// EntryBound means the chunk directly returns one known function, or
	// exactly one unconditional definition gives a module entry
	// a document function and the module is never written through a
	// computed key. The profile's contract is taken to hold even when the
	// module is also passed to code the analysis cannot see.
	EntryBound
	// EntryMissing means the module defines no field of that name.
	EntryMissing
	// EntryAmbiguous means the entry has several definitions or a
	// conditional one, so no single function is bound.
	EntryAmbiguous
	// EntryNotFunction means the entry is defined with a known value that
	// is not a document function.
	EntryNotFunction
)

var entryStatusNames = [...]string{
	EntryUnknown:     "unknown",
	EntryBound:       "bound",
	EntryMissing:     "missing",
	EntryAmbiguous:   "ambiguous",
	EntryNotFunction: "not-function",
}

func (status EntryStatus) String() string {
	if status < 0 || int(status) >= len(entryStatusNames) {
		return fmt.Sprintf("EntryStatus(%d)", int(status))
	}
	return entryStatusNames[status]
}

// Module is the table the chunk returns and the profile entries bound on
// it.
type Module struct {
	Status ModuleStatus
	// Table is the module table, set when Status is ModuleResolved or
	// ModuleProvisional.
	Table *Table
	// Returns are the return statements of the chunk itself, in source
	// order.
	Returns []*Node
	// Entries lists every entry the profile declares, in sorted name order,
	// when Table is set. It is empty otherwise and for a profile without a
	// chunk contract.
	Entries []EntryBinding
}

// EntryBinding is one declared entry and its definition in the document.
type EntryBinding struct {
	Name string
	// Entry is a copy of the profile declaration.
	Entry Entry
	// Available reports whether the entry's gate passes under the active
	// conditions.
	Available bool
	Status    EntryStatus
	// Function is the bound function, set when Status is EntryBound. Its
	// parameters take the entry's parameter types by position.
	Function *Function
	// Definitions are the nodes that define the field, in source order,
	// or the directly returned function definition.
	Definitions []*Node
}

// Module returns the module the chunk returns and its entries.
func (view *SemanticView) Module() Module {
	module := view.module
	module.Returns = slices.Clone(module.Returns)
	module.Entries = cloneBindings(module.Entries)
	return module
}

// Entries returns the module entry bindings in name order, or one binding
// named "return" when the chunk directly returns a resolved entry function.
// It is empty when no entry contract applies or the target is unresolved.
func (view *SemanticView) Entries() []EntryBinding {
	return cloneBindings(view.entries)
}

func cloneBindings(entries []EntryBinding) []EntryBinding {
	bindings := slices.Clone(entries)
	for index := range bindings {
		bindings[index].Entry = cloneEntry(bindings[index].Entry)
		bindings[index].Definitions = slices.Clone(bindings[index].Definitions)
	}
	return bindings
}

// resolveChunk refreshes the entry bindings and the parameter types they
// seed from the pass just finished.
func (state *inference) resolveChunk() {
	view := state.view
	view.module = state.resolveModule()
	view.entries = view.module.Entries
	if chunk := state.profile.Chunk; chunk != nil && chunk.Entry != nil {
		if target := state.returnedFunction(view.module.Returns); target != nil {
			view.entries = []EntryBinding{{
				Name: "return", Entry: *chunk.Entry, Available: true, Status: EntryBound,
				Function: target, Definitions: []*Node{target.node},
			}}
		} else {
			// Any returned function could escape to an unknown caller.
			for _, statement := range view.module.Returns {
				state.escape(state.values[presentChild(statement, RoleValue)])
			}
		}
	}
	if !state.interprocedural {
		return
	}
	seeds := make(map[*Binding]Value)
	for _, binding := range view.entries {
		if binding.Function != nil {
			seedParameters(state, seeds, binding.Function, binding.Entry)
		}
	}
	if !maps.EqualFunc(seeds, state.seeds, sameValue) {
		state.seeds = seeds
		state.changed = true
	}
}

// returnedFunction requires every chunk return to identify the same
// function. An unfinished literal still identifies itself while its body
// is being edited. Never choose a helper from the set of declarations.
func (state *inference) returnedFunction(statements []*Node) *Function {
	var target *Function
	for _, statement := range statements {
		first := presentChild(statement, RoleValue)
		if first == nil || statement.incomplete && first.kind != NodeFunctionExpression {
			return nil
		}
		value := state.values[first]
		if value.kind != ValueFunction || target != nil && target != value.function {
			return nil
		}
		target = value.function
	}
	return target
}

// resolveModule identifies the module and binds its named entries.
func (state *inference) resolveModule() Module {
	chunk := state.view.functions[0]
	module := Module{Returns: chunk.returns}
	var returned []*Table
	open, provisional, unknown, notTable := len(chunk.returns) == 0, false, false, false
	for _, statement := range chunk.returns {
		first := presentChild(statement, RoleValue)
		if first == nil {
			open = true
			continue
		}
		value := state.values[first]
		switch value.kind {
		case ValueTable:
			if !slices.Contains(returned, value.table) {
				returned = append(returned, value.table)
			}
			if statement.incomplete {
				provisional = true
			}
		case ValueUnknown, valueUnset:
			if statement.incomplete {
				open = true
			} else {
				unknown = true
			}
		default:
			notTable = true
		}
	}
	switch {
	case len(returned) == 1 && !open && !unknown && !notTable:
		module.Table = returned[0]
		module.Status = ModuleResolved
		if provisional {
			module.Status = ModuleProvisional
		}
	case len(returned) > 0:
		module.Status = ModuleAmbiguous
		// The host receives one of these tables, and which one is not
		// known, so no entry contract can be pinned on their functions.
		for _, table := range returned {
			state.escape(Value{kind: ValueTable, table: table})
		}
	case notTable:
		module.Status = ModuleNotTable
	case unknown:
		module.Status = ModuleUnknown
	default:
		module.Status, module.Table = state.candidateModule()
	}

	if module.Table != nil && state.profile.Chunk != nil {
		for _, name := range sortedNames(state.profile.Chunk.Entries) {
			module.Entries = append(module.Entries, state.bindEntry(module.Table, name))
		}
	}
	return module
}

// candidateModule picks the module while the chunk has no usable return.
// Candidates are the tables held by chunk-level locals. The table that
// defines a declared entry wins, then the table a function is declared on,
// then the only table there is. A tie at any step is ambiguous: the
// analysis does not guess between tables.
func (state *inference) candidateModule() (ModuleStatus, *Table) {
	var definesEntry, holdsFunction, all []*Table
	for _, table := range state.tableOrder {
		if !table.bound || !table.function.IsChunk() {
			continue
		}
		all = append(all, table)
		if state.profile.Chunk != nil {
			for name := range state.profile.Chunk.Entries {
				if table.fields[name] != nil {
					definesEntry = append(definesEntry, table)
					break
				}
			}
		}
		if table.targeted || holdsDocumentFunction(table) {
			holdsFunction = append(holdsFunction, table)
		}
	}
	for _, candidates := range [][]*Table{definesEntry, holdsFunction, all} {
		switch len(candidates) {
		case 0:
			continue
		case 1:
			return ModuleProvisional, candidates[0]
		default:
			return ModuleAmbiguous, nil
		}
	}
	return ModuleAbsent, nil
}

func holdsDocumentFunction(table *Table) bool {
	for _, field := range table.fields {
		for _, value := range field.values {
			if value.kind == ValueFunction {
				return true
			}
		}
	}
	return false
}

func (state *inference) bindEntry(table *Table, name string) EntryBinding {
	declared := state.profile.Chunk.Entries[name]
	binding := EntryBinding{
		Name:      name,
		Entry:     declared,
		Available: state.view.context.Available(declared.When),
	}
	field := table.fields[name]
	if field != nil {
		binding.Definitions = sourceOrdered(field.definitions)
	}
	// A write through a computed key can have set or replaced any field.
	if table.dynamic {
		binding.Status = EntryUnknown
		return binding
	}
	if field == nil {
		binding.Status = EntryMissing
		return binding
	}
	if len(field.definitions) != 1 || field.conditional {
		binding.Status = EntryAmbiguous
		return binding
	}
	switch value := field.values[0]; value.kind {
	case ValueFunction:
		binding.Status = EntryBound
		binding.Function = value.function
	case ValueUnknown, valueUnset:
		binding.Status = EntryUnknown
	default:
		binding.Status = EntryNotFunction
	}
	return binding
}

// seedParameters gives the parameters of an entry function the types the
// profile declares for them, by position. A function bound to several
// entries keeps only what they agree on.
func seedParameters(state *inference, seeds map[*Binding]Value, function *Function, entry Entry) {
	for position, parameter := range function.parameters {
		value := nilValue
		switch {
		case position < len(entry.Params):
			declared := entry.Params[position]
			switch {
			case declared.Variadic:
				value = unknownValue
			case declared.Optional && declared.Type.Optional == nil && declared.Type.Name != TypeNil:
				element := declared.Type
				value = state.typedRoot(Type{Optional: &element})
			default:
				value = state.typedRoot(declared.Type)
			}
		case len(entry.Params) > 0 && entry.Params[len(entry.Params)-1].Variadic:
			value = unknownValue
		}
		if existing, ok := seeds[parameter]; ok {
			value = joinValues(existing, value)
		}
		seeds[parameter] = value
	}
}
