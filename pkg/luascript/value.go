package luascript

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"math"
	"math/bits"
	"runtime/debug"
	"slices"
	"strconv"
	"sync"
	"unsafe"

	rt "github.com/cafecito-games/luascript/internal/runtime"
	"github.com/cafecito-games/luascript/internal/vm"
)

// ValueKind identifies the Lua type held by a Value.
type ValueKind uint8

// Supported ValueKind values returned by Value.Kind.
const (
	// KindNil represents Lua nil.
	KindNil ValueKind = iota
	// KindBool represents a Lua boolean.
	KindBool
	// KindInt represents a Lua 64-bit integer.
	KindInt
	// KindFloat represents a Lua 64-bit floating-point number.
	KindFloat
	// KindString represents a Lua string.
	KindString
	// KindTable represents a string-keyed Lua table.
	KindTable
	// KindList represents a dense 1-indexed integer-keyed Lua sequence table.
	// Dense 1-indexed arrays decode as KindList in both default and strict VMs.
	KindList
	// KindFunc represents a Go HostFunc wrapped for Lua calls.
	KindFunc
	// KindHandle represents an opaque host object with an explicit method set
	// and deterministic identity.
	KindHandle
	// KindUnsupported represents a Lua value (such as a Lua function or non-handle userdata)
	// that has no detached Go representation. Only non-strict VMs produce
	// KindUnsupported; strict VMs reject such values with ErrUnsupportedValue.
	// Call Value.UnsupportedType to retrieve the original Lua type name.
	KindUnsupported
)

// String returns a descriptive name for the kind. Note that KindInt reports
// "integer" and KindFloat reports "number", which diverges from Lua's type()
// function (where both report "number").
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
	case KindHandle:
		return "handle"
	case KindUnsupported:
		return "unsupported"
	default:
		return "unknown"
	}
}

// HostCall provides argument inspection, pooled handle creation, and explicit
// resource charging to host callbacks. A HostCall is valid only for the
// duration of the callback invocation; HostCall slots are pooled per VM across
// sibling callbacks and subsequent VM calls, so callers must not retain the
// *HostCall pointer past the callback return. After the callback returns, the
// slot is invalidated and cleared so late calls outside an active callback (as
// well as value copies of an expired HostCall) have no effect.
type HostCall struct {
	internal       vm.HostCall
	bridge         *valueBridge
	callGeneration uint64
	rawArgs        []rt.Value
	args           []Value
	decodedMask    uint64
	argDecodeErr   error
	receiver       *handleData
	callDepth      int32
	argsBase       int32
	argsReserved   bool
}

// Receiver returns the underlying Go value of the receiver handle for a handle
// index callback or handle method call, or nil if no handle receiver is present.
func (call *HostCall) Receiver() any {
	if call == nil || call.receiver == nil {
		return nil
	}
	return call.receiver.value
}

// Args returns a detached copy of all arguments passed from Lua to the host function.
func (call *HostCall) Args() []Value {
	if call == nil {
		return nil
	}
	if len(call.rawArgs) > 0 {
		out := make([]Value, len(call.rawArgs))
		for index := range call.rawArgs {
			out[index] = call.Arg(index)
		}
		return out
	}
	if len(call.args) == 0 {
		if call.receiver != nil && call.receiver.handleType != nil {
			return []Value{{
				kind:   KindHandle,
				frozen: true,
				scalar: call.receiver.generation,
				text:   call.receiver.handleType.name,
				ref:    call.receiver,
			}}
		}
		return nil
	}
	return slices.Clone(call.args)
}

// Arg returns argument at zero-based index, or Nil() if out of range.
func (call *HostCall) Arg(index int) Value {
	if call == nil {
		return Nil()
	}
	if len(call.rawArgs) > 0 {
		if index < 0 || index >= len(call.rawArgs) {
			return Nil()
		}
		return call.decodeRawArg(index)
	}
	if index == 0 && len(call.args) == 0 && call.receiver != nil && call.receiver.handleType != nil {
		return Value{
			kind:   KindHandle,
			frozen: true,
			scalar: call.receiver.generation,
			text:   call.receiver.handleType.name,
			ref:    call.receiver,
		}
	}
	if index < 0 || index >= len(call.args) {
		return Nil()
	}
	return call.args[index]
}

func (call *HostCall) decodeRawArg(index int) Value {
	raw := call.rawArgs[index]
	strict := call.bridge != nil && call.bridge.strict
	if converted, ok := decodeFastRuntimeValue(raw, strict); ok {
		return converted
	}
	if index < 64 && call.decodedMask&(uint64(1)<<uint(index)) != 0 {
		return call.args[index]
	}
	var runtimeInstance *rt.Runtime
	if call.bridge != nil {
		runtimeInstance = call.bridge.machine.Runtime()
	}
	decoder := newValueDecoder(runtimeInstance, strict)
	converted, err := decoder.convert(raw, 0)
	if err != nil {
		if call.argDecodeErr == nil {
			call.argDecodeErr = err
		}
		return Nil()
	}
	if index < 64 && call.bridge != nil {
		if !call.argsReserved {
			var base int
			call.args, base = call.bridge.acquireHostCallArgs(len(call.rawArgs))
			call.argsBase = int32(base)
			call.argsReserved = true
		}
		call.args[index] = converted
		call.decodedMask |= uint64(1) << uint(index)
	}
	return converted
}

// ArgInt extracts an integer argument at zero-based index.
func (call *HostCall) ArgInt(index int) (int64, error) {
	if call != nil && index >= 0 && index < len(call.rawArgs) {
		if v, ok := call.rawArgs[index].TryInt(); ok {
			return v, nil
		}
	}
	value := call.Arg(index)
	if value.kind != KindInt {
		return 0, fmt.Errorf("argument #%d: expected integer, got %s", index+1, value.typeName())
	}
	return int64(value.scalar), nil
}

// ArgString extracts a string argument at zero-based index.
func (call *HostCall) ArgString(index int) (string, error) {
	if call != nil && index >= 0 && index < len(call.rawArgs) {
		if s, ok := call.rawArgs[index].TryString(); ok {
			return s, nil
		}
	}
	value := call.Arg(index)
	if value.kind != KindString {
		return "", fmt.Errorf("argument #%d: expected string, got %s", index+1, value.typeName())
	}
	return value.text, nil
}

// ArgBool extracts a boolean argument at zero-based index.
func (call *HostCall) ArgBool(index int) (bool, error) {
	if call != nil && index >= 0 && index < len(call.rawArgs) {
		if b, ok := call.rawArgs[index].TryBool(); ok {
			return b, nil
		}
	}
	value := call.Arg(index)
	if value.kind != KindBool {
		return false, fmt.Errorf("argument #%d: expected boolean, got %s", index+1, value.typeName())
	}
	return value.scalar != 0, nil
}

// ChargeExecution charges metered execution units for host-side work.
// Charges on a HostCall retained after the callback returns are ignored.
func (call *HostCall) ChargeExecution(units uint64) {
	if call == nil {
		return
	}
	call.internal.ChargeExecution(units)
}

// ChargeMemory charges metered guest memory bytes for host-side allocations.
// Charges on a HostCall retained after the callback returns are ignored.
func (call *HostCall) ChargeMemory(bytes uint64) {
	if call == nil {
		return
	}
	call.internal.ChargeMemory(bytes)
}

// Context returns the context.Context associated with the active VM call,
// or context.Background() if none was provided or the HostCall has expired.
func (call *HostCall) Context() context.Context {
	if call == nil {
		return context.Background()
	}
	return call.internal.Context()
}

// Renew resets the active execution-unit and memory budget counters for the
// current call to zero, giving subsequent work after a real host wait a fresh
// budget against the VM's Limits. Cumulative Usage reported in EvalResult still
// reflects total resources consumed across all renewals.
//
// Callers should only invoke Renew after a genuine wait or yield point; calling
// Renew in a tight loop allows a script to execute without bound until its
// context.Context is canceled. Calling Renew on an expired HostCall is a no-op.
func (call *HostCall) Renew() {
	if call == nil {
		return
	}
	call.internal.Renew()
}

// HostFunc is a Go function callable from Lua scripts inside a bounded VM.
// Errors returned by a HostFunc preserve their Go error identity (for errors.Is
// and errors.As) when uncaught by Lua, and are also recorded in
// EvalResult.CallbackErrors (including when caught by Lua pcall or xpcall).
type HostFunc func(call *HostCall) ([]Value, error)

type frozenEntry struct {
	name  string
	key   rt.Value
	value Value
}

type frozenTableData struct {
	entries     []frozenEntry
	nonNilCount int
}

const smallTableMaxEntries = 8

func newFrozenTableData(n int) *frozenTableData {
	// Full small contexts can share one allocation with their entries:
	// frozen tables never grow, and the slice is never exposed to callers.
	// Keep exact-sized storage for other lengths.
	if n == smallTableMaxEntries {
		data := new(struct {
			frozenTableData
			storage [smallTableMaxEntries]frozenEntry
		})
		data.entries = data.storage[:]
		return &data.frozenTableData
	}
	return &frozenTableData{entries: make([]frozenEntry, n)}
}

type tableEntry struct {
	key   string
	value Value
}

type compactTableData struct {
	entries []tableEntry
}

type tableKey struct {
	name  string
	value rt.Value
}

type tableData struct {
	fields      map[string]Value
	keysOnce    sync.Once
	keys        []tableKey
	nonNilCount int
}

func (data *tableData) sortedKeys() ([]tableKey, int) {
	data.keysOnce.Do(func() {
		var keyBuffer [16]string
		names := keyBuffer[:0]
		if len(data.fields) > len(keyBuffer) {
			names = make([]string, 0, len(data.fields))
		}
		nonNilCount := 0
		for key, val := range data.fields {
			names = append(names, key)
			if !val.marshalsAsNil() {
				nonNilCount++
			}
		}
		slices.Sort(names)
		keys := make([]tableKey, len(names))
		for index, name := range names {
			keys[index] = tableKey{
				name:  name,
				value: rt.StringValue(name),
			}
		}
		data.keys = keys
		data.nonNilCount = nonNilCount
	})
	return data.keys, data.nonNilCount
}

type listData struct {
	items []Value
}

type funcData struct {
	callback HostFunc
}

// Value is a detached, immutable Go representation of a Lua value crossing the
// host/guest boundary. Tables and lists are materialized freshly per call so no
// mutable Lua state can leak across executions.
//
// Value is comparable with == and safe to use as a Go map key for all ValueKind
// values: primitives compare by value, while non-empty tables, lists, functions,
// and handles compare by identity (even if a handle wraps a non-comparable Go value).
type Value struct {
	kind   ValueKind
	frozen bool
	scalar uint64
	text   string
	ref    any
}

// PinnedValue is a Value whose immutable Lua representation has been pre-converted
// for reuse across calls on a specific VM via VM.Pin. Because PinnedValue is an
// alias for Value, it can be passed anywhere a Value is accepted.
type PinnedValue = Value

type pinnedValue struct {
	owner           *valueBridge
	original        Value
	runtimeValue    rt.Value
	subtreeHeight   int
	cpuCost         uint64
	memCost         uint64
	lastChargedCall uint64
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
// Lua code may mutate the table during a call, but those mutations are confined
// to that call's fresh Lua table and are never reflected back into fields or the
// returned Value. To return modified data to the host, return a table from Lua
// or invoke a Func callback.
func Table(fields map[string]Value) Value {
	if len(fields) == 0 {
		return Value{kind: KindTable}
	}
	return Value{kind: KindTable, ref: &tableData{fields: maps.Clone(fields)}}
}

func newTableValueOwned(fields map[string]Value) Value {
	if len(fields) == 0 {
		return Value{kind: KindTable}
	}
	return Value{kind: KindTable, ref: &tableData{fields: fields}}
}

func newCompactTableValueOwned(entries []tableEntry) Value {
	if len(entries) == 0 {
		return Value{kind: KindTable}
	}
	return Value{kind: KindTable, ref: &compactTableData{entries: entries}}
}

// FrozenTable returns a read-only Lua table initialized from string-keyed entries.
// Any attempt by Lua code to mutate the table or any nested Table/List inside it
// raises a runtime error.
func FrozenTable(fields map[string]Value) Value {
	if len(fields) == 0 {
		return Value{kind: KindTable, frozen: true}
	}
	data := newFrozenTableData(len(fields))
	entries := data.entries
	nonNilCount := 0
	if len(fields) <= smallTableMaxEntries {
		// Insertion-sort stack indexes as fields arrive. Each larger frozenEntry
		// (including its prepared runtime key) is written to the heap just once.
		var pending [smallTableMaxEntries]tableEntry
		var order [smallTableMaxEntries]int
		n := 0
		for name, val := range fields {
			pending[n] = tableEntry{name, val}
			j := n
			for j > 0 && name < pending[order[j-1]].key {
				order[j] = order[j-1]
				j--
			}
			order[j] = n
			n++
		}
		for i, idx := range order[:n] {
			e := pending[idx]
			entries[i] = frozenEntry{e.key, rt.StringValue(e.key), e.value}
			if !e.value.marshalsAsNil() {
				nonNilCount++
			}
		}
	} else {
		i := 0
		for name, val := range fields {
			entries[i] = frozenEntry{name, rt.StringValue(name), val}
			if !val.marshalsAsNil() {
				nonNilCount++
			}
			i++
		}
		slices.SortFunc(entries, func(left, right frozenEntry) int { return cmp.Compare(left.name, right.name) })
	}
	data.nonNilCount = nonNilCount
	return Value{kind: KindTable, ref: data, frozen: true}
}

// List returns a detached 1-indexed Lua sequence table initialized from items.
// Lua code may mutate the list during a call, but those mutations are confined
// to that call's fresh Lua table and are never reflected back into items or the
// returned Value. To return modified data to the host, return a list from Lua
// or invoke a Func callback.
func List(items []Value) Value {
	if len(items) == 0 {
		return Value{kind: KindList}
	}
	return Value{kind: KindList, ref: &listData{items: slices.Clone(items)}}
}

func newListValueOwned(items []Value) Value {
	if len(items) == 0 {
		return Value{kind: KindList}
	}
	return Value{kind: KindList, ref: &listData{items: items}}
}

// FrozenList returns a read-only 1-indexed Lua sequence table initialized from items.
// Any attempt by Lua code to mutate the list or any nested Table/List inside it
// raises a runtime error.
func FrozenList(items []Value) Value {
	if len(items) == 0 {
		return Value{kind: KindList, frozen: true}
	}
	return Value{kind: KindList, ref: &listData{items: slices.Clone(items)}, frozen: true}
}

// Func wraps a Go HostFunc so Lua scripts can call it.
func Func(name string, callback HostFunc) Value {
	if callback == nil {
		return Value{kind: KindFunc, text: name}
	}
	return Value{kind: KindFunc, text: name, ref: &funcData{callback: callback}}
}

// Kind returns the Lua type of the value.
func (value Value) Kind() ValueKind {
	return value.kind
}

// IsNil reports whether the value is nil.
func (value Value) IsNil() bool {
	return value.kind == KindNil
}

// UnsupportedType returns the original Lua type name (such as "function") and
// true when value is KindUnsupported.
func (value Value) UnsupportedType() (string, bool) {
	if value.kind != KindUnsupported {
		return "", false
	}
	return value.text, true
}

func (value Value) typeName() string {
	if value.kind == KindUnsupported && value.text != "" {
		return value.text
	}
	return value.kind.String()
}

func (value Value) marshalsAsNil() bool {
	if pinned, ok := value.ref.(*pinnedValue); ok && pinned != nil {
		return pinned.original.marshalsAsNil()
	}
	if value.kind == KindNil {
		return true
	}
	if value.kind == KindFunc {
		data, _ := value.ref.(*funcData)
		return data == nil || data.callback == nil
	}
	if value.kind == KindHandle {
		data, _ := value.ref.(*handleData)
		if data == nil {
			return true
		}
		if data.pool != nil || data.pinned != nil {
			return false
		}
		return data.handleType == nil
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

// AsTable returns a detached copy of the string-keyed entries and true if value is KindTable.
func (value Value) AsTable() (map[string]Value, bool) {
	if value.kind != KindTable {
		return nil, false
	}
	switch data := value.ref.(type) {
	case *pinnedValue:
		return data.original.AsTable()
	case *frozenTableData:
		copied := make(map[string]Value, len(data.entries))
		for _, entry := range data.entries {
			copied[entry.name] = entry.value
		}
		return copied, true
	case *compactTableData:
		copied := make(map[string]Value, len(data.entries))
		for _, entry := range data.entries {
			copied[entry.key] = entry.value
		}
		return copied, true
	case *tableData:
		copied := make(map[string]Value, len(data.fields))
		maps.Copy(copied, data.fields)
		return copied, true
	default:
		return make(map[string]Value), true
	}
}

// TableLen returns the number of entries in a KindTable value, or 0 if value
// is not a KindTable. It reads directly from the underlying table without cloning.
func (value Value) TableLen() int {
	if value.kind != KindTable {
		return 0
	}
	switch data := value.ref.(type) {
	case *pinnedValue:
		return data.original.TableLen()
	case *frozenTableData:
		return len(data.entries)
	case *compactTableData:
		return len(data.entries)
	case *tableData:
		return len(data.fields)
	default:
		return 0
	}
}

// TableGet returns the entry for key and true if value is KindTable and key is
// present. It reads directly from the underlying table without cloning.
func (value Value) TableGet(key string) (Value, bool) {
	if value.kind != KindTable {
		return Nil(), false
	}
	switch data := value.ref.(type) {
	case *pinnedValue:
		return data.original.TableGet(key)
	case *frozenTableData:
		entries := data.entries
		if len(entries) <= smallTableMaxEntries {
			for _, entry := range entries {
				if entry.name == key {
					return entry.value, true
				}
			}
			return Nil(), false
		}
		low, high := 0, len(entries)
		for low < high {
			middle := int(uint(low+high) >> 1)
			if entries[middle].name < key {
				low = middle + 1
			} else {
				high = middle
			}
		}
		if low < len(entries) && entries[low].name == key {
			return entries[low].value, true
		}
		return Nil(), false
	case *compactTableData:
		for _, entry := range data.entries {
			if entry.key == key {
				return entry.value, true
			}
		}
		return Nil(), false
	case *tableData:
		entry, ok := data.fields[key]
		if !ok {
			return Nil(), false
		}
		return entry, true
	default:
		return Nil(), false
	}
}

// TableEntries returns an iterator over the key-value entries of a KindTable
// value without cloning the underlying table. For non-table values or empty
// tables, the iterator yields no entries. Iteration order is unspecified.
func (value Value) TableEntries() iter.Seq2[string, Value] {
	return func(yield func(string, Value) bool) {
		if yield == nil || value.kind != KindTable {
			return
		}
		current := value
		for {
			pinned, ok := current.ref.(*pinnedValue)
			if !ok || pinned == nil {
				break
			}
			current = pinned.original
		}
		if current.kind != KindTable {
			return
		}
		switch data := current.ref.(type) {
		case *frozenTableData:
			for _, entry := range data.entries {
				if !yield(entry.name, entry.value) {
					return
				}
			}
		case *compactTableData:
			for _, entry := range data.entries {
				if !yield(entry.key, entry.value) {
					return
				}
			}
		case *tableData:
			for key, entry := range data.fields {
				if !yield(key, entry) {
					return
				}
			}
		}
	}
}

// AsList returns a detached copy of the sequence elements and true if value is KindList.
func (value Value) AsList() ([]Value, bool) {
	if value.kind != KindList {
		return nil, false
	}
	if pinned, ok := value.ref.(*pinnedValue); ok && pinned != nil {
		return pinned.original.AsList()
	}
	data, _ := value.ref.(*listData)
	if data == nil || len(data.items) == 0 {
		return []Value{}, true
	}
	return slices.Clone(data.items), true
}

type cachedRuntimeValue struct {
	value         rt.Value
	subtreeHeight int
}

type valueBridge struct {
	machine                         *vm.Machine
	strict                          bool
	pinning                         bool
	callSequence                    uint64
	argumentError                   *HostArgumentError
	secondArgumentError             *HostArgumentError
	callbackErrors                  []error
	results                         []Value
	result1                         Value
	resultBuffer                    []Value
	dirty                           bool
	pendingGlobals                  map[string]Value
	pendingArguments                []Value
	handleMetatables                map[*HandleType]*cachedHandleMetatable
	handleByValue                   map[handleIdentityKey]*rt.UserData
	handleByData                    map[*handleData]*rt.UserData
	handlePool                      []*handleData
	handlePoolUsed                  int
	handleGeneration                uint64
	pinnedHandles                   []*PinnedHandle
	userDataPool                    []*rt.UserData
	userDataPoolUsed                int
	convertedValues                 map[any]cachedRuntimeValue
	readOnlyNewIndex                *rt.GoFunction
	readOnlyNewIndexCPU             uint64
	readOnlyNewIndexMem             uint64
	readOnlyNewIndexLastChargedCall uint64
	rootHostCall                    HostCall
	nestedHostCalls                 []*HostCall
	hostCallDepth                   int
	hostCallGeneration              uint64
	hostCallArgs                    []Value
	skipBaseFn                      func(name string) bool
	buildGlobalsFn                  func(env *rt.Table) error
	buildArgumentsFn                func(buffer []rt.Value) ([]rt.Value, error)
	decodeResultsFn                 func(rawResults []rt.Value) error
	decodeResult1Fn                 func(rawVal rt.Value, hasResult bool) error
}

const (
	conversionCacheEntryBytes  = uint64(unsafe.Sizeof(any(nil)) + unsafe.Sizeof(cachedRuntimeValue{}))
	iterateKeyEntryBytes       = uint64(unsafe.Sizeof(any(nil)) + unsafe.Sizeof(Value{}))
	maxHostCallArgsCacheCap    = 64
	maxNestedHostCallsCacheCap = 16
)

func (call *HostCall) reset() {
	if call == nil {
		return
	}
	call.internal.Invalidate()
	call.bridge = nil
	call.callGeneration = 0
	call.callDepth = 0
	call.rawArgs = nil
	call.args = nil
	call.decodedMask = 0
	call.argsBase = 0
	call.argsReserved = false
	call.argDecodeErr = nil
	call.receiver = nil
}

func (bridge *valueBridge) resetHostCallPool() {
	if bridge.hostCallDepth > 0 {
		bridge.rootHostCall.reset()
		for i := 0; i < bridge.hostCallDepth-1 && i < len(bridge.nestedHostCalls); i++ {
			bridge.nestedHostCalls[i].reset()
		}
		bridge.hostCallDepth = 0
	}
	if cap(bridge.nestedHostCalls) > maxNestedHostCallsCacheCap {
		clear(bridge.nestedHostCalls)
		bridge.nestedHostCalls = nil
	}
	if len(bridge.hostCallArgs) > 0 {
		clear(bridge.hostCallArgs)
	}
	if cap(bridge.hostCallArgs) > maxHostCallArgsCacheCap {
		bridge.hostCallArgs = nil
	} else {
		bridge.hostCallArgs = bridge.hostCallArgs[:0]
	}
}

func (bridge *valueBridge) acquireHostCall(runtimeInstance *rt.Runtime, rawArgs []rt.Value, args []Value, receiver *handleData) *HostCall {
	depth := bridge.hostCallDepth
	var slot *HostCall
	if depth == 0 {
		slot = &bridge.rootHostCall
	} else {
		nestedIndex := depth - 1
		if nestedIndex < len(bridge.nestedHostCalls) {
			slot = bridge.nestedHostCalls[nestedIndex]
		} else {
			slot = new(HostCall)
			bridge.nestedHostCalls = append(bridge.nestedHostCalls, slot)
		}
	}
	bridge.hostCallDepth = depth + 1
	bridge.hostCallGeneration++
	if bridge.hostCallGeneration == 0 {
		bridge.hostCallGeneration = 1
	}
	slot.internal = bridge.machine.NewHostCall(runtimeInstance, nil)
	slot.bridge = bridge
	slot.callGeneration = bridge.hostCallGeneration
	slot.callDepth = int32(depth)
	slot.rawArgs = rawArgs
	slot.args = args
	slot.decodedMask = 0
	slot.argsBase = 0
	slot.argsReserved = false
	slot.argDecodeErr = nil
	slot.receiver = receiver
	return slot
}

func (bridge *valueBridge) isActiveHostCall(call *HostCall) bool {
	if call == nil || call.callGeneration == 0 || call.callDepth < 0 || int(call.callDepth) >= bridge.hostCallDepth {
		return false
	}
	var activeSlot *HostCall
	if call.callDepth == 0 {
		activeSlot = &bridge.rootHostCall
	} else {
		nestedIndex := int(call.callDepth) - 1
		if nestedIndex < len(bridge.nestedHostCalls) {
			activeSlot = bridge.nestedHostCalls[nestedIndex]
		}
	}
	return activeSlot != nil && activeSlot.callGeneration == call.callGeneration
}

func (bridge *valueBridge) releaseHostCall(slot *HostCall) {
	if slot == nil {
		return
	}
	if slot.argsReserved {
		bridge.releaseHostCallArgs(int(slot.argsBase))
	}
	slot.reset()
	if bridge.hostCallDepth > 0 {
		bridge.hostCallDepth--
	}
}

func (bridge *valueBridge) acquireHostCallArgs(count int) ([]Value, int) {
	base := len(bridge.hostCallArgs)
	needed := base + count
	if cap(bridge.hostCallArgs) < needed {
		bridge.hostCallArgs = slices.Grow(bridge.hostCallArgs, count)
	}
	bridge.hostCallArgs = bridge.hostCallArgs[:needed]
	return bridge.hostCallArgs[base:needed:needed], base
}

func (bridge *valueBridge) releaseHostCallArgs(base int) {
	if base < len(bridge.hostCallArgs) {
		clear(bridge.hostCallArgs[base:])
		bridge.hostCallArgs = bridge.hostCallArgs[:base]
	}
}

func (bridge *valueBridge) cacheConvertedValue(key any, runtimeValue rt.Value, subtreeHeight int) {
	runtimeInstance := bridge.machine.Runtime()
	if len(bridge.convertedValues) == 0 {
		if runtimeInstance != nil {
			runtimeInstance.RequireMem(decodedTableHeaderBytes)
		}
		if bridge.convertedValues == nil {
			bridge.convertedValues = make(map[any]cachedRuntimeValue)
		}
	}
	if _, exists := bridge.convertedValues[key]; !exists && runtimeInstance != nil {
		runtimeInstance.RequireMem(conversionCacheEntryBytes)
	}
	bridge.convertedValues[key] = cachedRuntimeValue{
		value:         runtimeValue,
		subtreeHeight: subtreeHeight,
	}
}

func (bridge *valueBridge) toRuntimeValue(value Value, depth int, forceFrozen bool) (rt.Value, error) {
	runtimeValue, _, err := bridge.toRuntimeValueWithHeight(value, depth, forceFrozen)
	return runtimeValue, err
}

func (bridge *valueBridge) toRuntimeValueWithHeight(value Value, depth int, forceFrozen bool) (rt.Value, int, error) {
	if depth > vm.MaxValueDepth() {
		return rt.NilValue, 0, ErrNestingTooDeep
	}
	runtimeInstance := bridge.machine.Runtime()
	if pinned, ok := value.ref.(*pinnedValue); ok && pinned != nil {
		if pinned.owner == bridge {
			if depth+pinned.subtreeHeight > vm.MaxValueDepth() {
				return rt.NilValue, 0, ErrNestingTooDeep
			}
			if pinned.lastChargedCall != bridge.callSequence {
				pinned.lastChargedCall = bridge.callSequence
				if pinned.cpuCost > 0 {
					runtimeInstance.RequireCPU(pinned.cpuCost)
				}
				if pinned.memCost > 0 {
					runtimeInstance.RequireMem(pinned.memCost)
				}
			}
			return pinned.runtimeValue, pinned.subtreeHeight, nil
		}
		return bridge.toRuntimeValueWithHeight(pinned.original, depth, forceFrozen)
	}
	switch value.kind {
	case KindNil:
		return rt.NilValue, 0, nil
	case KindBool:
		return rt.BoolValue(value.scalar != 0), 0, nil
	case KindInt:
		return rt.IntValue(int64(value.scalar)), 0, nil
	case KindFloat:
		return rt.FloatValue(math.Float64frombits(value.scalar)), 0, nil
	case KindString:
		runtimeInstance.RequireBytes(len(value.text))
		return rt.StringValue(value.text), 0, nil
	case KindTable:
		isFrozen := value.frozen || forceFrozen
		if isFrozen && value.ref != nil {
			if cached, ok := bridge.convertedValues[value.ref]; ok {
				if depth+cached.subtreeHeight > vm.MaxValueDepth() {
					return rt.NilValue, 0, ErrNestingTooDeep
				}
				return cached.value, cached.subtreeHeight, nil
			}
		}
		if frozen, ok := value.ref.(*frozenTableData); ok && frozen != nil {
			if unusedCPU := runtimeInstance.UnusedCPU(); unusedCPU > 0 && uint64(len(frozen.entries)) >= unusedCPU {
				runtimeInstance.RequireCPU(unusedCPU)
			}
			table := runtimeInstance.NewTableWithCapacity(0, frozen.nonNilCount)
			subtreeHeight := 0
			for _, entry := range frozen.entries {
				runtimeVal, childHeight, err := bridge.toRuntimeValueWithHeight(entry.value, depth+1, true)
				if err != nil {
					return rt.NilValue, 0, err
				}
				if childHeight+1 > subtreeHeight {
					subtreeHeight = childHeight + 1
				}
				if !runtimeVal.IsNil() {
					runtimeInstance.RequireBytes(len(entry.name))
				}
				runtimeInstance.InitStringField(table, entry.key, runtimeVal)
			}
			table.Freeze()
			result := rt.TableValue(table)
			bridge.cacheConvertedValue(value.ref, result, subtreeHeight)
			return result, subtreeHeight, nil
		}
		if compact, ok := value.ref.(*compactTableData); ok && compact != nil {
			if unusedMem := runtimeInstance.UnusedMem(); unusedMem > 0 && rt.TableHeaderSize >= unusedMem {
				runtimeInstance.RequireMem(rt.TableHeaderSize)
			}
			if unusedCPU := runtimeInstance.UnusedCPU(); unusedCPU > 0 && uint64(len(compact.entries)) >= unusedCPU {
				runtimeInstance.RequireCPU(unusedCPU)
			}
			var sortedBuffer [smallTableMaxEntries]tableEntry
			var sorted []tableEntry
			if len(compact.entries) <= len(sortedBuffer) {
				sorted = sortedBuffer[:len(compact.entries)]
				copy(sorted, compact.entries)
			} else {
				sorted = slices.Clone(compact.entries)
			}
			slices.SortFunc(sorted, func(left, right tableEntry) int {
				return cmp.Compare(left.key, right.key)
			})
			nonNilCount := 0
			for _, entry := range sorted {
				if !entry.value.marshalsAsNil() {
					nonNilCount++
				}
			}
			table := runtimeInstance.NewTableWithCapacity(0, nonNilCount)
			subtreeHeight := 0
			for _, entry := range sorted {
				runtimeVal, childHeight, err := bridge.toRuntimeValueWithHeight(entry.value, depth+1, isFrozen)
				if err != nil {
					return rt.NilValue, 0, err
				}
				if childHeight+1 > subtreeHeight {
					subtreeHeight = childHeight + 1
				}
				if !runtimeVal.IsNil() {
					runtimeInstance.RequireBytes(len(entry.key))
				}
				runtimeInstance.SetTable(table, rt.StringValue(entry.key), runtimeVal)
			}
			if isFrozen {
				table.Freeze()
			}
			result := rt.TableValue(table)
			if isFrozen {
				bridge.cacheConvertedValue(value.ref, result, subtreeHeight)
			}
			return result, subtreeHeight, nil
		}
		var data *tableData
		var fields map[string]Value
		if tableRef, ok := value.ref.(*tableData); ok && tableRef != nil {
			data = tableRef
			fields = tableRef.fields
		}
		if unusedMem := runtimeInstance.UnusedMem(); unusedMem > 0 && rt.TableHeaderSize >= unusedMem {
			runtimeInstance.RequireMem(rt.TableHeaderSize)
		}
		if unusedCPU := runtimeInstance.UnusedCPU(); unusedCPU > 0 && uint64(len(fields)) >= unusedCPU {
			runtimeInstance.RequireCPU(unusedCPU)
		}
		var keys []tableKey
		nonNilCount := 0
		if len(fields) > 0 {
			keys, nonNilCount = data.sortedKeys()
		}
		table := runtimeInstance.NewTableWithCapacity(0, nonNilCount)
		subtreeHeight := 0
		for _, key := range keys {
			entry, childHeight, err := bridge.toRuntimeValueWithHeight(fields[key.name], depth+1, isFrozen)
			if err != nil {
				return rt.NilValue, 0, err
			}
			if childHeight+1 > subtreeHeight {
				subtreeHeight = childHeight + 1
			}
			if !entry.IsNil() {
				runtimeInstance.RequireBytes(len(key.name))
			}
			runtimeInstance.SetTable(table, key.value, entry)
		}
		if isFrozen {
			table.Freeze()
		}
		result := rt.TableValue(table)
		if isFrozen && value.ref != nil {
			bridge.cacheConvertedValue(value.ref, result, subtreeHeight)
		}
		return result, subtreeHeight, nil
	case KindList:
		isFrozen := value.frozen || forceFrozen
		if isFrozen && value.ref != nil {
			if cached, ok := bridge.convertedValues[value.ref]; ok {
				if depth+cached.subtreeHeight > vm.MaxValueDepth() {
					return rt.NilValue, 0, ErrNestingTooDeep
				}
				return cached.value, cached.subtreeHeight, nil
			}
		}
		var items []Value
		if data, ok := value.ref.(*listData); ok && data != nil {
			items = data.items
		}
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
				if !isFrozen {
					// Match the runtime's power-of-two array sizing so appending to a mutable
					// list does not trigger an oversized non-power-of-two reallocation.
					capacity = max(4, 1<<bits.Len(uint(denseLength-1)))
				}
				table = runtimeInstance.NewTableWithCapacity(capacity, 0)
			}
		}
		if table == nil {
			table = runtimeInstance.NewTable()
		}
		subtreeHeight := 0
		for index, item := range items {
			entry, childHeight, err := bridge.toRuntimeValueWithHeight(item, depth+1, isFrozen)
			if err != nil {
				return rt.NilValue, 0, err
			}
			if childHeight+1 > subtreeHeight {
				subtreeHeight = childHeight + 1
			}
			runtimeInstance.SetTable(table, rt.IntValue(int64(index+1)), entry)
		}
		if isFrozen {
			table.Freeze()
		}
		result := rt.TableValue(table)
		if isFrozen && value.ref != nil {
			bridge.cacheConvertedValue(value.ref, result, subtreeHeight)
		}
		return result, subtreeHeight, nil
	case KindFunc:
		data, _ := value.ref.(*funcData)
		if data == nil || data.callback == nil {
			return rt.NilValue, 0, nil
		}
		if cached, ok := bridge.convertedValues[data]; ok {
			return cached.value, 0, nil
		}
		result := rt.FunctionValue(bridge.newHostGoFunction(value.text, data.callback))
		bridge.cacheConvertedValue(data, result, 0)
		return result, 0, nil
	case KindHandle:
		if bridge.pinning {
			return rt.NilValue, 0, fmt.Errorf("%w: handle values cannot be nested inside a pinned table or list", ErrNotPinnable)
		}
		runtimeValue, err := bridge.handleToRuntimeValue(value)
		return runtimeValue, 0, err
	case KindUnsupported:
		return rt.NilValue, 0, fmt.Errorf("%w: %s", ErrUnsupportedValue, value.typeName())
	default:
		return rt.NilValue, 0, fmt.Errorf("unsupported value kind: %v", value.kind)
	}
}

func (bridge *valueBridge) newHostGoFunction(functionName string, callback HostFunc) *rt.GoFunction {
	return bridge.newHostGoFunctionWithReceiver(functionName, callback, nil)
}

func (bridge *valueBridge) newHostGoFunctionWithReceiver(functionName string, callback HostFunc, receiverType *HandleType) *rt.GoFunction {
	return bridge.machine.NewGoFunction(functionName, func(thread *rt.Thread, continuation *rt.GoCont) (rt.Cont, error) {
		var hostCall *HostCall
		var argsMem uint64
		defer func() {
			if hostCall != nil {
				bridge.releaseHostCall(hostCall)
				hostCall = nil
			}
			if argsMem > 0 {
				thread.ReleaseMem(argsMem)
				argsMem = 0
			}
			if recovered := recover(); recovered != nil {
				bridge.machine.CaptureUsage()
				if _, isTerm := recovered.(rt.ContextTerminationError); isTerm {
					panic(recovered)
				}
				if _, isHostPanic := recovered.(*vm.PanicError); isHostPanic {
					panic(recovered)
				}
				panic(&vm.PanicError{
					Value: recovered,
					Stack: debug.Stack(),
				})
			}
		}()
		rawArgs := continuation.Etc()
		if len(rawArgs) > 0 {
			thread.RequireCPU(uint64(len(rawArgs)))
			argsMem = thread.RequireArrSize(unsafe.Sizeof(Value{}), len(rawArgs))
			if bridge.strict {
				var validator strictValidator
				validatorInit := false
				for index, rawArg := range rawArgs {
					if err := validateStrictArg(thread.Runtime, &validator, &validatorInit, rawArg); err != nil {
						thread.ReleaseMem(argsMem)
						argsMem = 0
						caught := isInsideProtectedCall(thread, continuation)
						argErr := &HostArgumentError{
							Function: functionName,
							Index:    index + 1,
							Err:      err,
							Caught:   caught,
						}
						if bridge.argumentError == nil {
							bridge.argumentError = argErr
							if !caught {
								bridge.machine.MarkPendingArgError()
							}
						} else if bridge.secondArgumentError == nil {
							bridge.secondArgumentError = argErr
						}
						return nil, err
					}
				}
			}
		}
		var receiver *handleData
		if receiverType != nil && len(rawArgs) > 0 {
			if data, ok := extractHandleReceiver(rawArgs[0], receiverType); ok {
				receiver = data
			}
		}
		hostCall = bridge.acquireHostCall(thread.Runtime, rawArgs, nil, receiver)
		results, err := callback(hostCall)
		decodeErr := hostCall.argDecodeErr
		bridge.releaseHostCall(hostCall)
		hostCall = nil
		if argsMem > 0 {
			thread.ReleaseMem(argsMem)
			argsMem = 0
		}
		thread.CheckCanceledSync()
		if err == nil && decodeErr != nil {
			return nil, decodeErr
		}
		if err != nil {
			thread.RequireMem(uint64(unsafe.Sizeof(err)))
			bridge.callbackErrors = append(bridge.callbackErrors, err)
			if !isInsideProtectedCall(thread, continuation) {
				bridge.machine.MarkPendingReturnError(err)
			}
			return nil, err
		}
		switch len(results) {
		case 0:
			return continuation.Next(), nil
		case 1:
			converted, err := bridge.toRuntimeValue(results[0], 0, false)
			if err != nil {
				if (errors.Is(err, ErrNestingTooDeep) || errors.Is(err, ErrUnsupportedValue) || errors.Is(err, ErrStaleHandle)) && !isInsideProtectedCall(thread, continuation) {
					bridge.machine.MarkPendingReturnError(err)
				}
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
				converted, err := bridge.toRuntimeValue(resultValue, 0, false)
				if err != nil {
					if (errors.Is(err, ErrNestingTooDeep) || errors.Is(err, ErrUnsupportedValue) || errors.Is(err, ErrStaleHandle)) && !isInsideProtectedCall(thread, continuation) {
						bridge.machine.MarkPendingReturnError(err)
					}
					return nil, err
				}
				rawResults = append(rawResults, converted)
			}
			next := continuation.Next()
			next.PushEtc(thread.Runtime, rawResults)
			return next, nil
		}
	})
}

func decodeFastRuntimeValue(value rt.Value, strict bool) (Value, bool) {
	switch value.Type() {
	case rt.NilType:
		return Nil(), true
	case rt.BoolType:
		return Bool(value.AsBool()), true
	case rt.IntType:
		return Int(value.AsInt()), true
	case rt.FloatType:
		return Float(value.AsFloat()), true
	case rt.StringType:
		return String(value.AsString()), true
	case rt.TableType:
		return Value{}, false
	case rt.UserDataType:
		if payload, ok := value.AsUserData().Value().(runtimeHandlePayload); ok && payload.data != nil && payload.data.handleType != nil {
			data := payload.data
			return Value{
				kind:   KindHandle,
				frozen: true,
				scalar: data.generation,
				text:   data.handleType.name,
				ref:    data,
			}, true
		}
		if strict {
			return Value{}, false
		}
		return Value{kind: KindUnsupported, text: value.TypeName()}, true
	default:
		if strict {
			return Value{}, false
		}
		return Value{kind: KindUnsupported, text: value.TypeName()}, true
	}
}

type strictValidator struct {
	runtime   *rt.Runtime
	seenSmall [decoderInlineCap]*rt.Table
	seenCount int
	seen      map[*rt.Table]struct{}
}

func validateStrictArg(runtimeInstance *rt.Runtime, validator *strictValidator, initialized *bool, value rt.Value) error {
	switch value.Type() {
	case rt.NilType, rt.BoolType, rt.IntType, rt.FloatType, rt.StringType:
		return nil
	case rt.UserDataType:
		if payload, ok := value.AsUserData().Value().(runtimeHandlePayload); ok && payload.data != nil && payload.data.handleType != nil {
			return nil
		}
		return fmt.Errorf("%w: %s", ErrUnsupportedValue, value.TypeName())
	case rt.TableType:
		if !*initialized {
			validator.runtime = runtimeInstance
			*initialized = true
		}
		return validator.validateTable(value.AsTable(), 0)
	default:
		return fmt.Errorf("%w: %s", ErrUnsupportedValue, value.TypeName())
	}
}

func (v *strictValidator) markSeen(table *rt.Table) bool {
	if v.seen != nil {
		if _, exists := v.seen[table]; exists {
			return false
		}
		v.seen[table] = struct{}{}
		return true
	}
	for index := range v.seenCount {
		if v.seenSmall[index] == table {
			return false
		}
	}
	if v.seenCount < len(v.seenSmall) {
		v.seenSmall[v.seenCount] = table
		v.seenCount++
		return true
	}
	v.seen = make(map[*rt.Table]struct{}, v.seenCount+1)
	for index := range v.seenCount {
		v.seen[v.seenSmall[index]] = struct{}{}
		v.seenSmall[index] = nil
	}
	v.seenCount = 0
	v.seen[table] = struct{}{}
	return true
}

func (v *strictValidator) validateValue(value rt.Value, depth int) error {
	if depth > vm.MaxValueDepth() {
		return ErrNestingTooDeep
	}
	switch value.Type() {
	case rt.NilType, rt.BoolType, rt.IntType, rt.FloatType, rt.StringType:
		return nil
	case rt.TableType:
		return v.validateTable(value.AsTable(), depth)
	case rt.UserDataType:
		if payload, ok := value.AsUserData().Value().(runtimeHandlePayload); ok && payload.data != nil && payload.data.handleType != nil {
			return nil
		}
		return fmt.Errorf("%w: %s", ErrUnsupportedValue, value.TypeName())
	default:
		return fmt.Errorf("%w: %s", ErrUnsupportedValue, value.TypeName())
	}
}

func (v *strictValidator) validateTable(table *rt.Table, depth int) error {
	if depth > vm.MaxValueDepth() {
		return ErrNestingTooDeep
	}
	if !v.markSeen(table) {
		return fmt.Errorf("%w: cyclic or shared table", ErrUnsupportedValue)
	}
	if v.runtime != nil {
		v.runtime.RequireCPU(1)
	}
	hasString := false
	hasInt := false
	var intCount int64
	var maxIntKey int64
	for key, val, ok := v.tableNext(table, rt.NilValue); ok && !key.IsNil(); key, val, ok = v.tableNext(table, key) {
		switch key.Type() {
		case rt.StringType:
			if hasInt {
				return fmt.Errorf("%w: table mixes string and integer keys", ErrUnsupportedValue)
			}
			hasString = true
			if v.runtime != nil {
				v.runtime.RequireCPU(1)
			}
			if err := v.validateValue(val, depth+1); err != nil {
				return fmt.Errorf("table key %q: %w", key.AsString(), err)
			}
		case rt.IntType:
			if hasString {
				return fmt.Errorf("%w: table mixes string and integer keys", ErrUnsupportedValue)
			}
			index := key.AsInt()
			if index < 1 {
				return fmt.Errorf("%w: table index %d must be positive", ErrUnsupportedValue, index)
			}
			hasInt = true
			intCount++
			if index > maxIntKey {
				maxIntKey = index
			}
			if v.runtime != nil {
				v.runtime.RequireCPU(1)
			}
			if err := v.validateValue(val, depth+1); err != nil {
				return fmt.Errorf("table index %d: %w", index, err)
			}
		default:
			return fmt.Errorf("%w: table key of type %s", ErrUnsupportedValue, key.TypeName())
		}
	}
	if hasInt && maxIntKey != intCount {
		return fmt.Errorf("%w: table has sparse integer keys", ErrUnsupportedValue)
	}
	return nil
}

func (v *strictValidator) tableNext(table *rt.Table, key rt.Value) (rt.Value, rt.Value, bool) {
	if v.runtime != nil {
		return v.runtime.TableNext(table, key)
	}
	return table.Next(key)
}

const (
	decodedTableHeaderBytes uint64 = 64
	decodedValueSizeBytes          = uint64(unsafe.Sizeof(Value{}))
	decodedEntryOverhead    uint64 = 48
)

var metatableNameKey = rt.StringValue("__name")

const decoderInlineCap = 4

type decoderMemoEntry struct {
	table *rt.Table
	value Value
}

type valueDecoder struct {
	runtime       *rt.Runtime
	strict        bool
	detachHandles bool
	seenSmall     [decoderInlineCap]*rt.Table
	seenCount     int
	seen          map[*rt.Table]struct{}
	activeSmall   [decoderInlineCap]*rt.Table
	activeCount   int
	active        map[*rt.Table]struct{}
	memoSmall     [decoderInlineCap]decoderMemoEntry
	memoCount     int
	memo          map[*rt.Table]Value
}

func newValueDecoder(runtimeInstance *rt.Runtime, strict bool) valueDecoder {
	return valueDecoder{
		runtime: runtimeInstance,
		strict:  strict,
	}
}

func (decoder *valueDecoder) markSeen(table *rt.Table) bool {
	if decoder.seen != nil {
		if _, exists := decoder.seen[table]; exists {
			return false
		}
		decoder.seen[table] = struct{}{}
		return true
	}
	for index := range decoder.seenCount {
		if decoder.seenSmall[index] == table {
			return false
		}
	}
	if decoder.seenCount < len(decoder.seenSmall) {
		decoder.seenSmall[decoder.seenCount] = table
		decoder.seenCount++
		return true
	}
	decoder.seen = make(map[*rt.Table]struct{}, decoder.seenCount+1)
	for index := range decoder.seenCount {
		decoder.seen[decoder.seenSmall[index]] = struct{}{}
		decoder.seenSmall[index] = nil
	}
	decoder.seenCount = 0
	decoder.seen[table] = struct{}{}
	return true
}

func (decoder *valueDecoder) markActive(table *rt.Table) bool {
	if decoder.active != nil {
		if _, cyclic := decoder.active[table]; cyclic {
			return false
		}
		decoder.active[table] = struct{}{}
		return true
	}
	for index := range decoder.activeCount {
		if decoder.activeSmall[index] == table {
			return false
		}
	}
	if decoder.activeCount < len(decoder.activeSmall) {
		decoder.activeSmall[decoder.activeCount] = table
		decoder.activeCount++
		return true
	}
	decoder.active = make(map[*rt.Table]struct{}, decoder.activeCount+1)
	for index := range decoder.activeCount {
		decoder.active[decoder.activeSmall[index]] = struct{}{}
		decoder.activeSmall[index] = nil
	}
	decoder.activeCount = 0
	decoder.active[table] = struct{}{}
	return true
}

func (decoder *valueDecoder) unmarkActive(table *rt.Table) {
	if decoder.active != nil {
		delete(decoder.active, table)
		return
	}
	if decoder.activeCount > 0 && decoder.activeSmall[decoder.activeCount-1] == table {
		decoder.activeCount--
		decoder.activeSmall[decoder.activeCount] = nil
		return
	}
	for index := range decoder.activeCount {
		if decoder.activeSmall[index] == table {
			last := decoder.activeCount - 1
			decoder.activeSmall[index] = decoder.activeSmall[last]
			decoder.activeSmall[last] = nil
			decoder.activeCount = last
			return
		}
	}
}

func (decoder *valueDecoder) lookupMemo(table *rt.Table) (Value, bool) {
	if decoder.memo != nil {
		cached, ok := decoder.memo[table]
		return cached, ok
	}
	for index := range decoder.memoCount {
		if decoder.memoSmall[index].table == table {
			return decoder.memoSmall[index].value, true
		}
	}
	return Value{}, false
}

func (decoder *valueDecoder) storeMemo(table *rt.Table, value Value) {
	if decoder.memo != nil {
		decoder.memo[table] = value
		return
	}
	if decoder.memoCount < len(decoder.memoSmall) {
		decoder.memoSmall[decoder.memoCount] = decoderMemoEntry{
			table: table,
			value: value,
		}
		decoder.memoCount++
		return
	}
	decoder.memo = make(map[*rt.Table]Value, decoder.memoCount+1)
	for index := range decoder.memoCount {
		entry := decoder.memoSmall[index]
		decoder.memo[entry.table] = entry.value
		decoder.memoSmall[index] = decoderMemoEntry{}
	}
	decoder.memoCount = 0
	decoder.memo[table] = value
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

func decodeScalar(value rt.Value) (Value, bool) {
	switch value.Type() {
	case rt.NilType:
		return Nil(), true
	case rt.BoolType:
		return Bool(value.AsBool()), true
	case rt.IntType:
		return Int(value.AsInt()), true
	case rt.FloatType:
		return Float(value.AsFloat()), true
	case rt.StringType:
		return String(value.AsString()), true
	default:
		return Value{}, false
	}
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
	case rt.UserDataType:
		if payload, ok := value.AsUserData().Value().(runtimeHandlePayload); ok && payload.data != nil && payload.data.handleType != nil {
			data := payload.data
			scalar := data.generation
			if decoder.detachHandles && (data.pool != nil || data.pinned != nil) {
				data = &handleData{
					handleType: data.handleType,
					value:      data.value,
				}
				scalar = 0
			}
			return Value{
				kind:   KindHandle,
				frozen: true,
				scalar: scalar,
				text:   data.handleType.name,
				ref:    data,
			}, nil
		}
		typeName := value.TypeName()
		if decoder.strict {
			return Value{}, fmt.Errorf("%w: %s", ErrUnsupportedValue, typeName)
		}
		return Value{kind: KindUnsupported, text: typeName}, nil
	default:
		typeName := value.TypeName()
		if decoder.strict {
			return Value{}, fmt.Errorf("%w: %s", ErrUnsupportedValue, typeName)
		}
		return Value{kind: KindUnsupported, text: typeName}, nil
	}
}

func (decoder *valueDecoder) tableNext(table *rt.Table, key rt.Value) (rt.Value, rt.Value, bool) {
	if decoder.runtime != nil {
		return decoder.runtime.TableNext(table, key)
	}
	return table.Next(key)
}

func (decoder *valueDecoder) looseTable(table *rt.Table, depth int) (Value, error) {
	if cached, ok := decoder.lookupMemo(table); ok {
		return cached, nil
	}
	if !decoder.markActive(table) {
		return Value{}, fmt.Errorf("%w: cyclic table", ErrUnsupportedValue)
	}
	decoder.chargeTable()
	defer decoder.unmarkActive(table)

	var smallEntries [smallTableMaxEntries]tableEntry
	smallCount := 0
	var fields map[string]Value
	inTableMode := false
	var sequence []Value
	var items map[int64]Value
	var lastIndex int64

	insertTableEntry := func(keyString string, converted Value) error {
		if fields != nil {
			if _, exists := fields[keyString]; exists {
				return fmt.Errorf("%w: table key %q collides with another key", ErrUnsupportedValue, keyString)
			}
			fields[keyString] = converted
			return nil
		}
		for index := range smallCount {
			if smallEntries[index].key == keyString {
				return fmt.Errorf("%w: table key %q collides with another key", ErrUnsupportedValue, keyString)
			}
		}
		if smallCount < len(smallEntries) {
			smallEntries[smallCount] = tableEntry{key: keyString, value: converted}
			smallCount++
			return nil
		}
		fields = make(map[string]Value, smallCount+1)
		for index := range smallCount {
			entry := smallEntries[index]
			fields[entry.key] = entry.value
		}
		smallCount = 0
		fields[keyString] = converted
		return nil
	}

	flushIntegers := func() {
		inTableMode = true
		totalIntegers := len(sequence) + len(items)
		if fields == nil && totalIntegers > len(smallEntries) {
			fields = make(map[string]Value, totalIntegers+1)
		}
		for seqIndex, seqVal := range sequence {
			keyString := strconv.FormatInt(int64(seqIndex+1), 10)
			if decoder.runtime != nil {
				decoder.runtime.RequireBytes(len(keyString))
			}
			if fields != nil {
				fields[keyString] = seqVal
			} else {
				smallEntries[smallCount] = tableEntry{key: keyString, value: seqVal}
				smallCount++
			}
		}
		sequence = nil
		for itemIndex, itemVal := range items {
			keyString := strconv.FormatInt(itemIndex, 10)
			if decoder.runtime != nil {
				decoder.runtime.RequireBytes(len(keyString))
			}
			if fields != nil {
				fields[keyString] = itemVal
			} else {
				smallEntries[smallCount] = tableEntry{key: keyString, value: itemVal}
				smallCount++
			}
		}
		items = nil
	}

	for key, val, ok := decoder.tableNext(table, rt.NilValue); ok && !key.IsNil(); key, val, ok = decoder.tableNext(table, key) {
		decoder.chargeEntry(0)
		converted, err := decoder.convert(val, depth+1)
		if err != nil {
			return Value{}, err
		}
		if !inTableMode && key.Type() == rt.IntType && key.AsInt() >= 1 {
			index := key.AsInt()
			if items == nil && index == int64(len(sequence)+1) {
				sequence = append(sequence, converted)
				lastIndex = index
			} else {
				if items == nil {
					items = make(map[int64]Value, len(sequence)+1)
					for seqIndex, seqVal := range sequence {
						items[int64(seqIndex+1)] = seqVal
					}
					sequence = nil
				}
				items[index] = converted
				lastIndex = max(lastIndex, index)
			}
			continue
		}
		if !inTableMode {
			flushIntegers()
		}
		keyString, extraBytes, err := decoder.formatLooseKey(key)
		if err != nil {
			return Value{}, err
		}
		if extraBytes > 0 && decoder.runtime != nil {
			decoder.runtime.RequireBytes(extraBytes)
		}
		if err := insertTableEntry(keyString, converted); err != nil {
			return Value{}, err
		}
	}

	var result Value
	switch {
	case fields != nil:
		result = newTableValueOwned(fields)
	case smallCount > 0:
		entries := make([]tableEntry, smallCount)
		copy(entries, smallEntries[:smallCount])
		result = newCompactTableValueOwned(entries)
	case sequence != nil:
		result = newListValueOwned(sequence)
	case items == nil:
		result = newTableValueOwned(nil)
	case lastIndex == int64(len(items)):
		list := make([]Value, len(items))
		for index, val := range items {
			list[index-1] = val
		}
		result = newListValueOwned(list)
	default:
		flushIntegers()
		if fields != nil {
			result = newTableValueOwned(fields)
		} else {
			entries := make([]tableEntry, smallCount)
			copy(entries, smallEntries[:smallCount])
			result = newCompactTableValueOwned(entries)
		}
	}

	decoder.storeMemo(table, result)
	return result, nil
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
			nameLength, _ := current.TryStringLen()
			return nameLength, nil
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

func isInsideProtectedCall(thread *rt.Thread, continuation rt.Cont) bool {
	return thread != nil && thread.IsProtectedError(continuation)
}

func (decoder *valueDecoder) strictTable(table *rt.Table, depth int) (Value, error) {
	if !decoder.markSeen(table) {
		return Value{}, fmt.Errorf("%w: cyclic or shared table", ErrUnsupportedValue)
	}
	decoder.chargeTable()

	var smallEntries [smallTableMaxEntries]tableEntry
	smallCount := 0
	var fields map[string]Value
	var sequence []Value
	var items map[int64]Value
	var lastIndex int64
	for key, val, ok := decoder.tableNext(table, rt.NilValue); ok && !key.IsNil(); key, val, ok = decoder.tableNext(table, key) {
		switch key.Type() {
		case rt.StringType:
			if sequence != nil || items != nil {
				return Value{}, fmt.Errorf("%w: table mixes string and integer keys", ErrUnsupportedValue)
			}
			decoder.chargeEntry(0)
			converted, err := decoder.convert(val, depth+1)
			if err != nil {
				return Value{}, fmt.Errorf("table key %q: %w", key.AsString(), err)
			}
			keyString := key.AsString()
			if fields != nil {
				fields[keyString] = converted
			} else if smallCount < len(smallEntries) {
				smallEntries[smallCount] = tableEntry{key: keyString, value: converted}
				smallCount++
			} else {
				fields = make(map[string]Value, smallCount+1)
				for index := range smallCount {
					entry := smallEntries[index]
					fields[entry.key] = entry.value
				}
				smallCount = 0
				fields[keyString] = converted
			}
		case rt.IntType:
			if fields != nil || smallCount > 0 {
				return Value{}, fmt.Errorf("%w: table mixes string and integer keys", ErrUnsupportedValue)
			}
			index := key.AsInt()
			if index < 1 {
				return Value{}, fmt.Errorf("%w: table index %d must be positive", ErrUnsupportedValue, index)
			}
			decoder.chargeEntry(0)
			converted, err := decoder.convert(val, depth+1)
			if err != nil {
				return Value{}, fmt.Errorf("table index %d: %w", index, err)
			}
			if items == nil && index == int64(len(sequence)+1) {
				sequence = append(sequence, converted)
				lastIndex = index
			} else {
				if items == nil {
					items = make(map[int64]Value, len(sequence)+1)
					for seqIndex, seqVal := range sequence {
						items[int64(seqIndex+1)] = seqVal
					}
					sequence = nil
				}
				items[index] = converted
				lastIndex = max(lastIndex, index)
			}
		default:
			return Value{}, fmt.Errorf("%w: table key of type %s", ErrUnsupportedValue, key.TypeName())
		}
	}
	if sequence != nil {
		return newListValueOwned(sequence), nil
	}
	if items == nil {
		if fields != nil {
			return newTableValueOwned(fields), nil
		}
		if smallCount > 0 {
			entries := make([]tableEntry, smallCount)
			copy(entries, smallEntries[:smallCount])
			return newCompactTableValueOwned(entries), nil
		}
		return newTableValueOwned(nil), nil
	}
	if lastIndex != int64(len(items)) {
		return Value{}, fmt.Errorf("%w: table has sparse integer keys", ErrUnsupportedValue)
	}
	list := make([]Value, len(items))
	for index, val := range items {
		list[index-1] = val
	}
	return newListValueOwned(list), nil
}
