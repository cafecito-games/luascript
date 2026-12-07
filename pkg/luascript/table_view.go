package luascript

import (
	rt "github.com/cafecito-games/luascript/internal/runtime"
)

// TableView is a read-only, zero-copy view of a live Lua table argument
// scoped to a single HostCall invocation.
//
// A TableView reads directly from the underlying Lua runtime table without
// decoding it into a detached luascript.Value map or slice. It is valid only
// for the duration of the owning HostCall; once the callback returns, all
// methods on a retained TableView (including nested views obtained via Table or
// TableIndex) become safe no-ops returning zero values.
type TableView struct {
	table          *rt.Table
	call           *HostCall
	bridge         *valueBridge
	callGeneration uint64
}

// TableArg returns a read-only zero-copy view over the Lua table at zero-based
// argument index, or a zero TableView and false if the argument is missing, not
// a Lua table, or the HostCall is no longer active.
//
// A TableView is valid only for the duration of the HostCall invocation; calls
// on a retained TableView after the callback returns are safe no-ops returning
// zero values.
func (call *HostCall) TableArg(index int) (TableView, bool) {
	if call == nil || call.bridge == nil || !call.internal.IsValid() || !call.bridge.isActiveHostCall(call) {
		return TableView{}, false
	}
	if index < 0 || index >= len(call.rawArgs) {
		return TableView{}, false
	}
	tbl, ok := call.rawArgs[index].TryTable()
	if !ok || tbl == nil {
		return TableView{}, false
	}
	return TableView{
		table:          tbl,
		call:           call,
		bridge:         call.bridge,
		callGeneration: call.callGeneration,
	}, true
}

// Valid reports whether view refers to a live Lua table in an active HostCall.
func (view TableView) Valid() bool {
	return view.table != nil &&
		view.call != nil &&
		view.bridge != nil &&
		view.callGeneration != 0 &&
		view.call.callGeneration == view.callGeneration &&
		view.bridge.isActiveHostCall(view.call)
}

// Len returns the total number of non-nil entries in the table in O(1), or 0 if
// the view is no longer valid.
func (view TableView) Len() int {
	if !view.Valid() {
		return 0
	}
	return view.table.TableEntryCount()
}

func (view TableView) runtime() *rt.Runtime {
	if view.bridge == nil {
		return nil
	}
	return view.bridge.machine.Runtime()
}

// SeqLen returns the Lua sequence border length (#t) of the table, or 0 if the
// view is no longer valid.
func (view TableView) SeqLen() int {
	if !view.Valid() {
		return 0
	}
	if r := view.runtime(); r != nil {
		r.RequireCPU(1)
		return int(r.TableLen(view.table))
	}
	return int(view.table.Len())
}

func (view TableView) rawGetString(key string) rt.Value {
	if !view.Valid() {
		return rt.NilValue
	}
	if r := view.runtime(); r != nil {
		r.RequireCPU(1)
		return r.TableGet(view.table, rt.StringValue(key))
	}
	return view.table.Get(rt.StringValue(key))
}

func (view TableView) rawGetInt(index int64) rt.Value {
	if !view.Valid() {
		return rt.NilValue
	}
	if r := view.runtime(); r != nil {
		r.RequireCPU(1)
		return r.TableGet(view.table, rt.IntValue(index))
	}
	return view.table.Get(rt.IntValue(index))
}

func (view TableView) decodeValue(raw rt.Value) (Value, bool) {
	if raw.IsNil() {
		return Nil(), false
	}
	if converted, ok := decodeFastRuntimeValue(raw, view.bridge.strict); ok {
		return converted, true
	}
	decoder := newValueDecoder(view.runtime(), view.bridge.strict)
	converted, err := decoder.convert(raw, 0)
	if err != nil {
		return Nil(), false
	}
	return converted, true
}

// Has reports whether the string key is present (non-nil) in the table.
func (view TableView) Has(key string) bool {
	return !view.rawGetString(key).IsNil()
}

// Get returns the value at string key and true if present, or Nil() and false
// if absent or if the view is invalid. Primitive and handle values are returned
// without heap allocation; nested tables are decoded into a detached Value
// (use Table for zero-copy nested table traversal).
func (view TableView) Get(key string) (Value, bool) {
	raw := view.rawGetString(key)
	if raw.IsNil() {
		return Nil(), false
	}
	return view.decodeValue(raw)
}

// String returns the string value at key and true if present and a Lua string.
func (view TableView) String(key string) (string, bool) {
	return view.rawGetString(key).TryString()
}

// Int returns the int64 value at key and true if present and a Lua integer.
func (view TableView) Int(key string) (int64, bool) {
	return view.rawGetString(key).TryInt()
}

// Float returns the float64 value at key (widening a Lua integer if needed) and
// true if present and numeric.
func (view TableView) Float(key string) (float64, bool) {
	raw := view.rawGetString(key)
	switch raw.Type() {
	case rt.FloatType:
		return raw.AsFloat(), true
	case rt.IntType:
		return float64(raw.AsInt()), true
	default:
		return 0, false
	}
}

// Bool returns the boolean value at key and true if present and a Lua boolean.
func (view TableView) Bool(key string) (bool, bool) {
	return view.rawGetString(key).TryBool()
}

// Table returns a read-only zero-copy TableView for the nested Lua table at key,
// scoped to the same HostCall, or a zero TableView and false if absent or not a
// Lua table.
func (view TableView) Table(key string) (TableView, bool) {
	raw := view.rawGetString(key)
	child, ok := raw.TryTable()
	if !ok || child == nil {
		return TableView{}, false
	}
	return TableView{
		table:          child,
		call:           view.call,
		bridge:         view.bridge,
		callGeneration: view.callGeneration,
	}, true
}

// GetIndex returns the value at 1-based integer key index and true if present,
// or Nil() and false if absent or if the view is invalid.
func (view TableView) GetIndex(index int64) (Value, bool) {
	raw := view.rawGetInt(index)
	if raw.IsNil() {
		return Nil(), false
	}
	return view.decodeValue(raw)
}

// TableIndex returns a read-only zero-copy TableView for the nested Lua table
// at 1-based integer key index, scoped to the same HostCall.
func (view TableView) TableIndex(index int64) (TableView, bool) {
	raw := view.rawGetInt(index)
	child, ok := raw.TryTable()
	if !ok || child == nil {
		return TableView{}, false
	}
	return TableView{
		table:          child,
		call:           view.call,
		bridge:         view.bridge,
		callGeneration: view.callGeneration,
	}, true
}

func (view TableView) tableNext(key rt.Value) (rt.Value, rt.Value, bool) {
	if r := view.runtime(); r != nil {
		r.RequireCPU(1)
		return r.TableNext(view.table, key)
	}
	return view.table.Next(key)
}

// ForEach calls fn for each key-value pair in the table until fn returns false
// or all entries have been visited. Iteration order is unspecified.
func (view TableView) ForEach(fn func(key, val Value) bool) {
	if fn == nil || !view.Valid() {
		return
	}
	for key, val, ok := view.tableNext(rt.NilValue); ok && !key.IsNil(); key, val, ok = view.tableNext(key) {
		kVal, kOK := view.decodeValue(key)
		if !kOK {
			continue
		}
		vVal, _ := view.decodeValue(val)
		if !fn(kVal, vVal) || !view.Valid() {
			return
		}
	}
}

// ForEachString calls fn for each string-keyed entry in the table until fn
// returns false or all entries have been visited. Non-string keys are skipped.
// Iteration order is unspecified.
func (view TableView) ForEachString(fn func(key string, val Value) bool) {
	if fn == nil || !view.Valid() {
		return
	}
	for key, val, ok := view.tableNext(rt.NilValue); ok && !key.IsNil(); key, val, ok = view.tableNext(key) {
		keyStr, isString := key.TryString()
		if !isString {
			continue
		}
		vVal, _ := view.decodeValue(val)
		if !fn(keyStr, vVal) || !view.Valid() {
			return
		}
	}
}
