package luascript

import (
	"fmt"
	"maps"
	"slices"

	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/vm"
)

// ValueKind identifies the Lua type held by a Value.
type ValueKind uint8

const (
	KindNil ValueKind = iota
	KindBool
	KindInt
	KindFloat
	KindString
	KindTable
	KindList
	KindFunc
)

// String returns the Lua-style name for the kind.
func (kind ValueKind) String() string {
	switch kind {
	case KindNil:
		return "nil"
	case KindBool:
		return "boolean"
	case KindInt:
		return "integer"
	case KindFloat:
		return "number"
	case KindString:
		return "string"
	case KindTable, KindList:
		return "table"
	case KindFunc:
		return "function"
	default:
		return "unknown"
	}
}

// HostCall provides argument inspection and explicit resource charging to host callbacks.
type HostCall struct {
	internal *vm.HostCall
	args     []Value
}

// Args returns all arguments passed from Lua to the host function.
func (call *HostCall) Args() []Value {
	return call.args
}

// Arg returns argument at zero-based index, or Nil() if out of range.
func (call *HostCall) Arg(index int) Value {
	if index < 0 || index >= len(call.args) {
		return Nil()
	}
	return call.args[index]
}

// ArgInt extracts an integer argument at zero-based index.
func (call *HostCall) ArgInt(index int) (int64, error) {
	value := call.Arg(index)
	if value.kind != KindInt {
		return 0, fmt.Errorf("argument #%d: expected integer, got %s", index+1, value.kind)
	}
	return value.intVal, nil
}

// ArgString extracts a string argument at zero-based index.
func (call *HostCall) ArgString(index int) (string, error) {
	value := call.Arg(index)
	if value.kind != KindString {
		return "", fmt.Errorf("argument #%d: expected string, got %s", index+1, value.kind)
	}
	return value.strVal, nil
}

// ArgBool extracts a boolean argument at zero-based index.
func (call *HostCall) ArgBool(index int) (bool, error) {
	value := call.Arg(index)
	if value.kind != KindBool {
		return false, fmt.Errorf("argument #%d: expected boolean, got %s", index+1, value.kind)
	}
	return value.boolVal, nil
}

// ChargeExecution charges metered execution units for host-side work.
func (call *HostCall) ChargeExecution(units uint64) {
	call.internal.ChargeExecution(units)
}

// ChargeMemory charges metered guest memory bytes for host-side allocations.
func (call *HostCall) ChargeMemory(bytes uint64) {
	call.internal.ChargeMemory(bytes)
}

// HostFunc is a Go function callable from Lua scripts inside a bounded VM.
type HostFunc func(call *HostCall) ([]Value, error)

// Value is a detached, immutable Go representation of a Lua value crossing the
// host/guest boundary. Tables and lists are materialized freshly per call so no
// mutable Lua state can leak across executions.
type Value struct {
	kind     ValueKind
	boolVal  bool
	intVal   int64
	floatVal float64
	strVal   string
	tableVal map[string]Value
	listVal  []Value
	frozen   bool
	funcName string
	funcVal  HostFunc
}

// Nil returns a Lua nil value.
func Nil() Value {
	return Value{kind: KindNil}
}

// Bool returns a Lua boolean value.
func Bool(value bool) Value {
	return Value{kind: KindBool, boolVal: value}
}

// Int returns a Lua 64-bit integer value.
func Int(value int64) Value {
	return Value{kind: KindInt, intVal: value}
}

// Float returns a Lua 64-bit floating-point value.
func Float(value float64) Value {
	return Value{kind: KindFloat, floatVal: value}
}

// String returns a Lua string value.
func String(value string) Value {
	return Value{kind: KindString, strVal: value}
}

// Table returns a detached Lua table initialized from string-keyed entries.
func Table(fields map[string]Value) Value {
	return Value{kind: KindTable, tableVal: fields}
}

// FrozenTable returns a read-only Lua table initialized from string-keyed entries.
// Any attempt by Lua code to mutate a frozen table raises a runtime error.
func FrozenTable(fields map[string]Value) Value {
	return Value{kind: KindTable, tableVal: fields, frozen: true}
}

// List returns a detached 1-indexed Lua sequence table initialized from items.
func List(items []Value) Value {
	return Value{kind: KindList, listVal: items}
}

// FrozenList returns a read-only 1-indexed Lua sequence table initialized from items.
func FrozenList(items []Value) Value {
	return Value{kind: KindList, listVal: items, frozen: true}
}

// Func wraps a Go HostFunc so Lua scripts can call it.
func Func(name string, callback HostFunc) Value {
	return Value{kind: KindFunc, funcName: name, funcVal: callback}
}

// Kind returns the Lua type of the value.
func (value Value) Kind() ValueKind {
	return value.kind
}

// IsNil reports whether the value is nil.
func (value Value) IsNil() bool {
	return value.kind == KindNil
}

// AsBool returns the boolean value and true if value is KindBool.
func (value Value) AsBool() (bool, bool) {
	if value.kind != KindBool {
		return false, false
	}
	return value.boolVal, true
}

// AsInt returns the int64 value and true if value is KindInt.
func (value Value) AsInt() (int64, bool) {
	if value.kind != KindInt {
		return 0, false
	}
	return value.intVal, true
}

// AsFloat returns the float64 value (widening KindInt if needed) and true if numeric.
func (value Value) AsFloat() (float64, bool) {
	switch value.kind {
	case KindFloat:
		return value.floatVal, true
	case KindInt:
		return float64(value.intVal), true
	default:
		return 0, false
	}
}

// AsString returns the string value and true if value is KindString.
func (value Value) AsString() (string, bool) {
	if value.kind != KindString {
		return "", false
	}
	return value.strVal, true
}

// AsTable returns the string-keyed entries and true if value is KindTable.
func (value Value) AsTable() (map[string]Value, bool) {
	if value.kind != KindTable {
		return nil, false
	}
	return value.tableVal, true
}

// AsList returns the sequence elements and true if value is KindList.
func (value Value) AsList() ([]Value, bool) {
	if value.kind != KindList {
		return nil, false
	}
	return value.listVal, true
}

type valueBridge struct {
	machine       *vm.Machine
	strict        bool
	argumentError *HostArgumentError
}

func (bridge *valueBridge) toRuntimeValue(value Value, depth int) (rt.Value, error) {
	if depth > vm.MaxValueDepth() {
		return rt.NilValue, ErrNestingTooDeep
	}
	runtimeInstance := bridge.machine.Runtime()
	switch value.kind {
	case KindNil:
		return rt.NilValue, nil
	case KindBool:
		return rt.BoolValue(value.boolVal), nil
	case KindInt:
		return rt.IntValue(value.intVal), nil
	case KindFloat:
		return rt.FloatValue(value.floatVal), nil
	case KindString:
		runtimeInstance.RequireBytes(len(value.strVal))
		return rt.StringValue(value.strVal), nil
	case KindTable:
		table := runtimeInstance.NewTable()
		// Sort keys so table layout and nested object IDs are 100% deterministic.
		keys := slices.Sorted(maps.Keys(value.tableVal))
		for _, key := range keys {
			entry, err := bridge.toRuntimeValue(value.tableVal[key], depth+1)
			if err != nil {
				return rt.NilValue, err
			}
			runtimeInstance.SetTable(table, rt.StringValue(key), entry)
		}
		if value.frozen {
			table.Freeze()
		}
		return rt.TableValue(table), nil
	case KindList:
		table := runtimeInstance.NewTable()
		for idx, item := range value.listVal {
			entry, err := bridge.toRuntimeValue(item, depth+1)
			if err != nil {
				return rt.NilValue, err
			}
			runtimeInstance.SetTable(table, rt.IntValue(int64(idx+1)), entry)
		}
		if value.frozen {
			table.Freeze()
		}
		return rt.TableValue(table), nil
	case KindFunc:
		if value.funcVal == nil {
			return rt.NilValue, nil
		}
		callback := value.funcVal
		goFunction := bridge.machine.NewHostFunction(value.funcName, func(call *vm.HostCall) ([]rt.Value, error) {
			rawArgs := call.Arguments()
			goArgs := make([]Value, len(rawArgs))
			decoder := newValueDecoder(bridge.strict)
			for idx, rawArg := range rawArgs {
				converted, err := decoder.convert(rawArg, 0)
				if err != nil {
					if bridge.strict && bridge.argumentError == nil {
						bridge.argumentError = &HostArgumentError{Function: value.funcName, Index: idx + 1, Err: err}
					}
					return nil, err
				}
				goArgs[idx] = converted
			}
			results, err := callback(&HostCall{
				internal: call,
				args:     goArgs,
			})
			if err != nil {
				return nil, err
			}
			rawResults := make([]rt.Value, len(results))
			for idx, res := range results {
				converted, err := bridge.toRuntimeValue(res, 0)
				if err != nil {
					return nil, err
				}
				rawResults[idx] = converted
			}
			return rawResults, nil
		})
		return rt.FunctionValue(goFunction), nil
	default:
		return rt.NilValue, fmt.Errorf("unsupported value kind: %v", value.kind)
	}
}

type valueDecoder struct {
	seen map[*rt.Table]struct{}
}

func newValueDecoder(strict bool) valueDecoder {
	if strict {
		return valueDecoder{seen: make(map[*rt.Table]struct{})}
	}
	return valueDecoder{}
}

func (decoder valueDecoder) convert(value rt.Value, depth int) (Value, error) {
	if depth > vm.MaxValueDepth() {
		return Value{}, ErrNestingTooDeep
	}
	switch value.Type() {
	case rt.NilType:
		return Nil(), nil
	case rt.BoolType:
		return Bool(value.AsBool()), nil
	case rt.IntType:
		return Int(value.AsInt()), nil
	case rt.FloatType:
		return Float(value.AsFloat()), nil
	case rt.StringType:
		return String(value.AsString()), nil
	case rt.TableType:
		table := value.AsTable()
		if decoder.seen != nil {
			return decoder.strictTable(table, depth)
		}
		fields := make(map[string]Value)
		key, val, ok := table.Next(rt.NilValue)
		for ok && !key.IsNil() {
			converted, err := decoder.convert(val, depth+1)
			if err != nil {
				return Value{}, err
			}
			keyStr, _ := key.ToString()
			fields[keyStr] = converted
			key, val, ok = table.Next(key)
		}
		return Table(fields), nil
	default:
		if decoder.seen != nil {
			return Value{}, fmt.Errorf("%w: %s", ErrUnsupportedValue, value.TypeName())
		}
		return Nil(), nil
	}
}

func (decoder valueDecoder) strictTable(table *rt.Table, depth int) (Value, error) {
	if _, seen := decoder.seen[table]; seen {
		return Value{}, fmt.Errorf("%w: cyclic or shared table", ErrUnsupportedValue)
	}
	decoder.seen[table] = struct{}{}

	var fields map[string]Value
	var items map[int64]Value
	var lastIndex int64
	for key, val, ok := table.Next(rt.NilValue); ok && !key.IsNil(); key, val, ok = table.Next(key) {
		switch key.Type() {
		case rt.StringType:
			if items != nil {
				return Value{}, fmt.Errorf("%w: table mixes string and integer keys", ErrUnsupportedValue)
			}
			if fields == nil {
				fields = make(map[string]Value)
			}
			converted, err := decoder.convert(val, depth+1)
			if err != nil {
				return Value{}, fmt.Errorf("table key %q: %w", key.AsString(), err)
			}
			fields[key.AsString()] = converted
		case rt.IntType:
			if fields != nil {
				return Value{}, fmt.Errorf("%w: table mixes string and integer keys", ErrUnsupportedValue)
			}
			index := key.AsInt()
			if index < 1 {
				return Value{}, fmt.Errorf("%w: table index %d must be positive", ErrUnsupportedValue, index)
			}
			if items == nil {
				items = make(map[int64]Value)
			}
			converted, err := decoder.convert(val, depth+1)
			if err != nil {
				return Value{}, fmt.Errorf("table index %d: %w", index, err)
			}
			items[index] = converted
			lastIndex = max(lastIndex, index)
		default:
			return Value{}, fmt.Errorf("%w: table key of type %s", ErrUnsupportedValue, key.TypeName())
		}
	}
	if items == nil {
		return Table(fields), nil
	}
	if lastIndex != int64(len(items)) {
		return Value{}, fmt.Errorf("%w: table has sparse integer keys", ErrUnsupportedValue)
	}
	list := make([]Value, len(items))
	for index, val := range items {
		list[index-1] = val
	}
	return List(list), nil
}
