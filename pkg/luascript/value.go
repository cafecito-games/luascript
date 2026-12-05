package luascript

import (
	"fmt"
	"math"
	"math/bits"
	"slices"
	"strings"
	"unsafe"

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
	internal vm.HostCall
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
	return int64(value.scalar), nil
}

// ArgString extracts a string argument at zero-based index.
func (call *HostCall) ArgString(index int) (string, error) {
	value := call.Arg(index)
	if value.kind != KindString {
		return "", fmt.Errorf("argument #%d: expected string, got %s", index+1, value.kind)
	}
	return value.text, nil
}

// ArgBool extracts a boolean argument at zero-based index.
func (call *HostCall) ArgBool(index int) (bool, error) {
	value := call.Arg(index)
	if value.kind != KindBool {
		return false, fmt.Errorf("argument #%d: expected boolean, got %s", index+1, value.kind)
	}
	return value.scalar != 0, nil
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

type frozenTableData struct {
	fields      map[string]Value
	keys        []rt.Value
	nonNilCount int
}

// Value is a detached, immutable Go representation of a Lua value crossing the
// host/guest boundary. Tables and lists are materialized freshly per call so no
// mutable Lua state can leak across executions.
type Value struct {
	kind   ValueKind
	frozen bool
	scalar uint64
	text   string
	ref    any
}

// Nil returns a Lua nil value.
func Nil() Value {
	return Value{kind: KindNil}
}

// Bool returns a Lua boolean value.
func Bool(value bool) Value {
	var bits uint64
	if value {
		bits = 1
	}
	return Value{kind: KindBool, scalar: bits}
}

// Int returns a Lua 64-bit integer value.
func Int(value int64) Value {
	return Value{kind: KindInt, scalar: uint64(value)}
}

// Float returns a Lua 64-bit floating-point value.
func Float(value float64) Value {
	return Value{kind: KindFloat, scalar: math.Float64bits(value)}
}

// String returns a Lua string value.
func String(value string) Value {
	return Value{kind: KindString, text: value}
}

// Table returns a detached Lua table initialized from string-keyed entries.
func Table(fields map[string]Value) Value {
	return Value{kind: KindTable, ref: fields}
}

// FrozenTable returns a read-only Lua table initialized from string-keyed entries.
// Any attempt by Lua code to mutate a frozen table raises a runtime error.
// Callers must not mutate fields after passing it to FrozenTable.
func FrozenTable(fields map[string]Value) Value {
	if len(fields) == 0 {
		return Value{kind: KindTable, ref: fields, frozen: true}
	}
	keys := make([]rt.Value, 0, len(fields))
	nonNilCount := 0
	for key, val := range fields {
		keys = append(keys, rt.StringValue(key))
		if !val.marshalsAsNil() {
			nonNilCount++
		}
	}
	slices.SortFunc(keys, func(left, right rt.Value) int {
		return strings.Compare(left.AsString(), right.AsString())
	})
	return Value{
		kind:   KindTable,
		ref:    &frozenTableData{fields: fields, keys: keys, nonNilCount: nonNilCount},
		frozen: true,
	}
}

// List returns a detached 1-indexed Lua sequence table initialized from items.
func List(items []Value) Value {
	return Value{kind: KindList, ref: items}
}

// FrozenList returns a read-only 1-indexed Lua sequence table initialized from items.
func FrozenList(items []Value) Value {
	return Value{kind: KindList, ref: items, frozen: true}
}

// Func wraps a Go HostFunc so Lua scripts can call it.
func Func(name string, callback HostFunc) Value {
	return Value{kind: KindFunc, text: name, ref: callback}
}

// Kind returns the Lua type of the value.
func (value Value) Kind() ValueKind {
	return value.kind
}

// IsNil reports whether the value is nil.
func (value Value) IsNil() bool {
	return value.kind == KindNil
}

func (value Value) marshalsAsNil() bool {
	if value.kind == KindNil {
		return true
	}
	if value.kind == KindFunc {
		callback, _ := value.ref.(HostFunc)
		return callback == nil
	}
	return false
}

// AsBool returns the boolean value and true if value is KindBool.
func (value Value) AsBool() (bool, bool) {
	if value.kind != KindBool {
		return false, false
	}
	return value.scalar != 0, true
}

// AsInt returns the int64 value and true if value is KindInt.
func (value Value) AsInt() (int64, bool) {
	if value.kind != KindInt {
		return 0, false
	}
	return int64(value.scalar), true
}

// AsFloat returns the float64 value (widening KindInt if needed) and true if numeric.
func (value Value) AsFloat() (float64, bool) {
	switch value.kind {
	case KindFloat:
		return math.Float64frombits(value.scalar), true
	case KindInt:
		return float64(int64(value.scalar)), true
	default:
		return 0, false
	}
}

// AsString returns the string value and true if value is KindString.
func (value Value) AsString() (string, bool) {
	if value.kind != KindString {
		return "", false
	}
	return value.text, true
}

// AsTable returns the string-keyed entries and true if value is KindTable.
func (value Value) AsTable() (map[string]Value, bool) {
	if value.kind != KindTable {
		return nil, false
	}
	switch data := value.ref.(type) {
	case *frozenTableData:
		return data.fields, true
	case map[string]Value:
		return data, true
	default:
		return nil, true
	}
}

// AsList returns the sequence elements and true if value is KindList.
func (value Value) AsList() ([]Value, bool) {
	if value.kind != KindList {
		return nil, false
	}
	items, _ := value.ref.([]Value)
	return items, true
}

type valueBridge struct {
	machine              *vm.Machine
	strict               bool
	argumentError        *HostArgumentError
	argumentErrorInPcall bool
	argumentErrorCPU     uint64
	argumentErrorLine    int
	secondArgumentError  *HostArgumentError
	subsequentHostCall   string
	results              []Value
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
		return rt.BoolValue(value.scalar != 0), nil
	case KindInt:
		return rt.IntValue(int64(value.scalar)), nil
	case KindFloat:
		return rt.FloatValue(math.Float64frombits(value.scalar)), nil
	case KindString:
		runtimeInstance.RequireBytes(len(value.text))
		return rt.StringValue(value.text), nil
	case KindTable:
		if frozen, ok := value.ref.(*frozenTableData); ok {
			vm.EnsureTableCapacityBudget(runtimeInstance, 0, frozen.nonNilCount)
			table := runtimeInstance.NewTableWithCapacity(0, frozen.nonNilCount)
			for _, key := range frozen.keys {
				keyName := key.AsString()
				entry, err := bridge.toRuntimeValue(frozen.fields[keyName], depth+1)
				if err != nil {
					return rt.NilValue, err
				}
				if !entry.IsNil() {
					runtimeInstance.RequireBytes(len(keyName))
				}
				runtimeInstance.SetTable(table, key, entry)
			}
			table.Freeze()
			return rt.TableValue(table), nil
		}
		fields, _ := value.ref.(map[string]Value)
		if unusedMem := runtimeInstance.UnusedMem(); unusedMem > 0 && rt.TableHeaderSize >= unusedMem {
			runtimeInstance.RequireMem(rt.TableHeaderSize)
		}
		if unusedCPU := runtimeInstance.UnusedCPU(); unusedCPU > 0 && uint64(len(fields)) >= unusedCPU {
			runtimeInstance.RequireCPU(unusedCPU)
		}
		nonNilCount := countNonNilFields(fields)
		vm.EnsureTableCapacityBudget(runtimeInstance, 0, nonNilCount)
		table := runtimeInstance.NewTableWithCapacity(0, nonNilCount)
		if len(fields) > 0 {
			// Sort keys so table layout and nested object IDs are 100% deterministic.
			var keyBuffer [16]string
			keys := keyBuffer[:0]
			if len(fields) > len(keyBuffer) {
				keys = make([]string, 0, len(fields))
			}
			for key := range fields {
				keys = append(keys, key)
			}
			slices.Sort(keys)
			for _, key := range keys {
				entry, err := bridge.toRuntimeValue(fields[key], depth+1)
				if err != nil {
					return rt.NilValue, err
				}
				if !entry.IsNil() {
					runtimeInstance.RequireBytes(len(key))
				}
				runtimeInstance.SetTable(table, rt.StringValue(key), entry)
			}
		}
		if value.frozen {
			table.Freeze()
		}
		return rt.TableValue(table), nil
	case KindList:
		items, _ := value.ref.([]Value)
		var table *rt.Table
		unusedCPU := runtimeInstance.UnusedCPU()
		if len(items) > 0 && (unusedCPU == 0 || uint64(len(items)) < unusedCPU) {
			denseLength := 0
			for denseLength < len(items) && !items[denseLength].marshalsAsNil() {
				denseLength++
			}
			hasSparseTail := false
			for index := denseLength; index < len(items); index++ {
				if !items[index].marshalsAsNil() {
					hasSparseTail = true
					break
				}
			}
			if denseLength > 0 && !hasSparseTail {
				capacity := denseLength
				if !value.frozen {
					// Match the runtime's power-of-two array sizing so appending to a mutable
					// list does not trigger an oversized non-power-of-two reallocation.
					capacity = max(4, 1<<bits.Len(uint(denseLength-1)))
				}
				vm.EnsureTableCapacityBudget(runtimeInstance, capacity, 0)
				table = runtimeInstance.NewTableWithCapacity(capacity, 0)
			}
		}
		if table == nil {
			table = runtimeInstance.NewTable()
		}
		for index, item := range items {
			entry, err := bridge.toRuntimeValue(item, depth+1)
			if err != nil {
				return rt.NilValue, err
			}
			runtimeInstance.SetTable(table, rt.IntValue(int64(index+1)), entry)
		}
		if value.frozen {
			table.Freeze()
		}
		return rt.TableValue(table), nil
	case KindFunc:
		callback, _ := value.ref.(HostFunc)
		if callback == nil {
			return rt.NilValue, nil
		}
		functionName := value.text
		goFunction := bridge.machine.NewGoFunction(functionName, func(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error) {
			defer func() {
				if recovered := recover(); recovered != nil {
					bridge.machine.CaptureUsage()
					panic(recovered)
				}
			}()
			rawArgs := continuation.Etc()
			var goArgs []Value
			if len(rawArgs) > 0 {
				goArgs = make([]Value, len(rawArgs))
				decoder := newValueDecoder(thread.Runtime, bridge.strict)
				for index, rawArg := range rawArgs {
					converted, err := decoder.convert(rawArg, 0)
					if err != nil {
						if bridge.strict {
							argErr := &HostArgumentError{Function: functionName, Index: index + 1, Err: err}
							if bridge.argumentError == nil {
								bridge.argumentError = argErr
								bridge.argumentErrorInPcall = isInsideProtectedCall(continuation)
								bridge.argumentErrorCPU = thread.Runtime.UsedResources().Cpu
								bridge.argumentErrorLine = callerLuaLine(continuation)
							} else if bridge.secondArgumentError == nil {
								bridge.secondArgumentError = argErr
							}
						}
						return nil, err
					}
					goArgs[index] = converted
				}
			}
			if bridge.strict && bridge.argumentError != nil && bridge.argumentErrorInPcall && bridge.subsequentHostCall == "" {
				bridge.subsequentHostCall = functionName
			}
			hostCall := HostCall{
				internal: vm.NewHostCall(thread.Runtime, rawArgs),
				args:     goArgs,
			}
			results, err := callback(&hostCall)
			if err != nil {
				return nil, err
			}
			switch len(results) {
			case 0:
				return continuation.Next(), nil
			case 1:
				converted, err := bridge.toRuntimeValue(results[0], 0)
				if err != nil {
					return nil, err
				}
				return continuation.PushingNext1(thread.Runtime, converted), nil
			default:
				var rawBuffer [4]rt.Value
				rawResults := rawBuffer[:0]
				if len(results) > len(rawBuffer) {
					rawResults = make([]rt.Value, 0, len(results))
				}
				for _, resultValue := range results {
					converted, err := bridge.toRuntimeValue(resultValue, 0)
					if err != nil {
						return nil, err
					}
					rawResults = append(rawResults, converted)
				}
				next := continuation.Next()
				next.PushEtc(thread.Runtime, rawResults)
				return next, nil
			}
		})
		return rt.FunctionValue(goFunction), nil
	default:
		return rt.NilValue, fmt.Errorf("unsupported value kind: %v", value.kind)
	}
}

const (
	decodedTableHeaderBytes uint64 = 64
	decodedValueSizeBytes          = uint64(unsafe.Sizeof(Value{}))
	decodedEntryOverhead    uint64 = 48
)

var metatableNameKey = rt.StringValue("__name")

func countNonNilFields(fields map[string]Value) int {
	count := 0
	for _, value := range fields {
		if !value.marshalsAsNil() {
			count++
		}
	}
	return count
}

type valueDecoder struct {
	runtime *rt.Runtime
	strict  bool
	seen    map[*rt.Table]struct{}
	active  map[*rt.Table]struct{}
}

func newValueDecoder(runtimeInstance *rt.Runtime, strict bool) valueDecoder {
	return valueDecoder{
		runtime: runtimeInstance,
		strict:  strict,
	}
}

func (decoder *valueDecoder) chargeTable() {
	if decoder.runtime == nil {
		return
	}
	decoder.runtime.RequireCPU(1)
	decoder.runtime.RequireMem(decodedTableHeaderBytes)
}

func (decoder *valueDecoder) chargeEntry(extraKeyBytes int) {
	if decoder.runtime == nil {
		return
	}
	decoder.runtime.RequireCPU(1)
	bytes := decodedValueSizeBytes + decodedEntryOverhead
	if extraKeyBytes > 0 {
		bytes += uint64(extraKeyBytes)
	}
	decoder.runtime.RequireMem(bytes)
}

func (decoder *valueDecoder) convert(value rt.Value, depth int) (Value, error) {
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
		if decoder.strict {
			return decoder.strictTable(table, depth)
		}
		return decoder.looseTable(table, depth)
	default:
		if decoder.strict {
			return Value{}, fmt.Errorf("%w: %s", ErrUnsupportedValue, value.TypeName())
		}
		return Nil(), nil
	}
}

func (decoder *valueDecoder) looseTable(table *rt.Table, depth int) (Value, error) {
	if decoder.active == nil {
		decoder.active = make(map[*rt.Table]struct{})
	}
	if _, cyclic := decoder.active[table]; cyclic {
		return Value{}, fmt.Errorf("%w: cyclic table", ErrUnsupportedValue)
	}
	decoder.chargeTable()
	decoder.active[table] = struct{}{}
	defer delete(decoder.active, table)

	fields := make(map[string]Value)
	for key, val, ok := table.Next(rt.NilValue); ok && !key.IsNil(); key, val, ok = table.Next(key) {
		decoder.chargeEntry(0)
		converted, err := decoder.convert(val, depth+1)
		if err != nil {
			return Value{}, err
		}
		keyString, extraBytes, err := decoder.formatLooseKey(key)
		if err != nil {
			return Value{}, err
		}
		if extraBytes > 0 && decoder.runtime != nil {
			decoder.runtime.RequireBytes(extraBytes)
		}
		fields[keyString] = converted
	}
	return Table(fields), nil
}

func (decoder *valueDecoder) formatLooseKey(key rt.Value) (string, int, error) {
	switch key.Type() {
	case rt.StringType:
		return key.AsString(), 0, nil
	case rt.TableType, rt.UserDataType:
		nameBytes, err := validateMetatableNameChain(key)
		if err != nil {
			return "", 0, err
		}
		if nameBytes > 0 && decoder.runtime != nil {
			decoder.runtime.RequireBytes(nameBytes)
		}
		formatted, _ := key.ToString()
		extra := max(len(formatted)-nameBytes, 0)
		return formatted, extra, nil
	default:
		formatted, _ := key.ToString()
		return formatted, len(formatted), nil
	}
}

func validateMetatableNameChain(value rt.Value) (int, error) {
	var visitedTables map[*rt.Table]struct{}
	var visitedUserData map[*rt.UserData]struct{}
	current := value
	for depth := 0; depth <= vm.MaxValueDepth(); depth++ {
		var meta *rt.Table
		switch current.Type() {
		case rt.TableType:
			table := current.AsTable()
			if visitedTables == nil {
				visitedTables = make(map[*rt.Table]struct{}, 4)
			}
			if _, seen := visitedTables[table]; seen {
				return 0, fmt.Errorf("%w: cyclic metatable __name", ErrUnsupportedValue)
			}
			visitedTables[table] = struct{}{}
			meta = table.Metatable()
		case rt.UserDataType:
			userData := current.AsUserData()
			if visitedUserData == nil {
				visitedUserData = make(map[*rt.UserData]struct{}, 4)
			}
			if _, seen := visitedUserData[userData]; seen {
				return 0, fmt.Errorf("%w: cyclic metatable __name", ErrUnsupportedValue)
			}
			visitedUserData[userData] = struct{}{}
			meta = userData.Metatable()
		case rt.StringType:
			return len(current.AsString()), nil
		default:
			return 0, nil
		}
		if meta == nil {
			return 0, nil
		}
		nameValue := rt.RawGet(meta, metatableNameKey)
		if nameValue.IsNil() {
			return 0, nil
		}
		current = nameValue
	}
	return 0, ErrNestingTooDeep
}

func isInsideProtectedCall(continuation rt.Cont) bool {
	for current := continuation.Parent(); current != nil; current = current.Parent() {
		switch current.(type) {
		case *rt.LuaCont, *rt.GoCont:
			continue
		}
		info := current.DebugInfo()
		if info != nil && info.Source == "[Go]" && info.CurrentLine == 0 && (info.Name == "pcall" || info.Name == "xpcall") {
			return true
		}
	}
	return false
}

func callerLuaLine(continuation rt.Cont) int {
	for current := continuation; current != nil; current = current.Parent() {
		if _, ok := current.(*rt.LuaCont); ok {
			if info := current.DebugInfo(); info != nil && info.CurrentLine > 0 {
				return int(info.CurrentLine)
			}
			return 0
		}
	}
	return 0
}

func (decoder *valueDecoder) strictTable(table *rt.Table, depth int) (Value, error) {
	if decoder.seen == nil {
		decoder.seen = make(map[*rt.Table]struct{})
	}
	if _, seen := decoder.seen[table]; seen {
		return Value{}, fmt.Errorf("%w: cyclic or shared table", ErrUnsupportedValue)
	}
	decoder.chargeTable()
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
			decoder.chargeEntry(0)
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
			decoder.chargeEntry(0)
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
