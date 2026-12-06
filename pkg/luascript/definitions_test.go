package luascript_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cafecito-games/luascript/pkg/luascript"
)

func TestRenderDefinitionsCoreSemantics(t *testing.T) {
	mobHandle, err := luascript.NewHandleType("Mob", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"hp": func(*luascript.HostCall) ([]luascript.Value, error) {
				return nil, nil
			},
			"take_damage": func(*luascript.HostCall) ([]luascript.Value, error) {
				return nil, nil
			},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"hp", "take_damage"}, mobHandle.MethodNames())

	surface := luascript.HostSurface{
		Enums: []luascript.SurfaceEnum{
			{
				Name:        "Faction",
				Description: "Entity allegiance.",
				Values:      []string{"neutral", "ally", "enemy", "ally"},
			},
		},
		Handles: []luascript.SurfaceHandle{
			{
				Description: "Live mob handle.",
				HandleType:  mobHandle,
				Fields: []luascript.SurfaceField{
					{Name: "id", Type: "string"},
					{Name: "faction", Type: "Faction"},
				},
				Methods: []luascript.SurfaceFunction{
					{
						Name:        "take_damage",
						Description: "Apply damage and return remaining HP.",
						Params: []luascript.SurfaceParam{
							{Name: "amount", Type: "int32"},
							{Name: "source", Type: "string | nil", Optional: true},
						},
						Returns: []luascript.SurfaceReturn{
							{Type: "int64"},
						},
					},
				},
			},
		},
		Fields: []luascript.SurfaceField{
			{
				Name: "blackboard",
				Fields: []luascript.SurfaceField{
					{
						Name: "custom",
						Fields: []luascript.SurfaceField{
							{Name: "get", Type: "any"},
							{Name: "count", Type: "int32|int64"},
						},
					},
					{
						Name: "items",
						Type: "list<table>",
						Fields: []luascript.SurfaceField{
							{Name: "name", Type: "string"},
							{Name: "weight", Type: "float64"},
						},
					},
					{Name: "owner", Type: "Mob | nil", Optional: true},
				},
			},
			{Name: "tick", Type: "int64"},
		},
		Functions: []luascript.SurfaceFunction{
			{
				Name: "blackboard.custom.get",
				Params: []luascript.SurfaceParam{
					{Name: "key", Type: "string"},
					{Name: "fallback", Type: "int32 | int64 | nil"},
				},
				Returns: []luascript.SurfaceReturn{
					{Type: "any"},
				},
			},
			{
				Name: "observe",
				Params: []luascript.SurfaceParam{
					{Name: "ref", Type: "string"},
				},
				Returns: []luascript.SurfaceReturn{
					{
						Type:      "table | nil",
						ClassName: "Observed",
						Fields: []luascript.SurfaceField{
							{Name: "id", Type: "string"},
							{Name: "hp", Type: "int32"},
						},
					},
				},
			},
		},
	}

	rendered, err := luascript.RenderDefinitions(surface, luascript.DefinitionsOptions{})
	require.NoError(t, err)
	output := string(rendered)

	// Valid Lua 5.5 syntax.
	_, err = luascript.Compile("host.meta.lua", rendered, luascript.CompileOptions{
		MaxSourceBytes: len(rendered) + 1024,
	})
	require.NoError(t, err, "rendered definitions must compile as valid Lua 5.5:\n%s", output)

	// Enum rendered as ---@alias with deduplicated, sorted values.
	assert.Contains(t, output, "---@alias Faction")
	assert.Contains(t, output, `---| "ally"`)
	assert.Contains(t, output, `---| "enemy"`)
	assert.Contains(t, output, `---| "neutral"`)

	// Handle class includes both explicit typed method and discovered HandleType method.
	assert.Contains(t, output, "---@class Mob")
	assert.Contains(t, output, "---@field faction Faction")
	assert.Contains(t, output, "---@field id string")
	assert.Contains(t, output, "---@field hp fun(self: Mob, ...: any): ...")
	assert.Contains(t, output, "---@field take_damage fun(self: Mob, amount: integer, source?: string): integer # Apply damage and return remaining HP.")

	// Nested record classes emitted before enclosing classes.
	customClassPos := indexOf(t, output, "---@class BlackboardCustom\n")
	itemsClassPos := indexOf(t, output, "---@class BlackboardItemsItem\n")
	blackboardClassPos := indexOf(t, output, "---@class Blackboard\n")
	assert.Less(t, customClassPos, blackboardClassPos, "nested class must be emitted before enclosing class")
	assert.Less(t, itemsClassPos, blackboardClassPos, "inline list element class must be emitted before enclosing class")

	// Method shadows same-named field, union deduplicated, required nullable keeps | nil, optional drops redundant | nil.
	assert.Contains(t, output, "---@field count integer\n")
	assert.Contains(t, output, "---@field get fun(key: string, fallback: integer | nil): any\n")
	assert.NotContains(t, output, "---@field get any\n")
	assert.Contains(t, output, "---@field items BlackboardItemsItem[]\n")
	assert.Contains(t, output, "---@field owner? Mob\n")

	// Structured return value class emitted before function that returns it.
	observedClassPos := indexOf(t, output, "---@class Observed\n")
	observeFuncPos := indexOf(t, output, "function observe(ref) end\n")
	assert.Less(t, observedClassPos, observeFuncPos)
	assert.Contains(t, output, "---@return Observed | nil\n")
}

func TestRenderDefinitionsDeterminism(t *testing.T) {
	surfaceA := luascript.HostSurface{
		Enums: []luascript.SurfaceEnum{
			{Name: "ZEnum", Values: []string{"b", "a"}},
			{Name: "AEnum", Values: []string{"y", "x"}},
		},
		Fields: []luascript.SurfaceField{
			{
				Name: "ctx",
				Fields: []luascript.SurfaceField{
					{Name: "z", Type: "int32"},
					{Name: "a", Type: "string"},
				},
			},
			{Name: "alpha", Type: "bool"},
		},
		Functions: []luascript.SurfaceFunction{
			{Name: "ctx.zeta", Returns: []luascript.SurfaceReturn{{Type: "nil"}}},
			{Name: "ctx.alpha", Returns: []luascript.SurfaceReturn{{Type: "bool"}}},
			{Name: "emit", Params: []luascript.SurfaceParam{{Name: "msg", Type: "string"}}},
		},
	}

	surfaceB := luascript.HostSurface{
		Enums: []luascript.SurfaceEnum{
			{Name: "AEnum", Values: []string{"x", "y"}},
			{Name: "ZEnum", Values: []string{"a", "b"}},
		},
		Fields: []luascript.SurfaceField{
			{Name: "alpha", Type: "bool"},
			{
				Name: "ctx",
				Fields: []luascript.SurfaceField{
					{Name: "a", Type: "string"},
					{Name: "z", Type: "int32"},
				},
			},
		},
		Functions: []luascript.SurfaceFunction{
			{Name: "emit", Params: []luascript.SurfaceParam{{Name: "msg", Type: "string"}}},
			{Name: "ctx.alpha", Returns: []luascript.SurfaceReturn{{Type: "bool"}}},
			{Name: "ctx.zeta", Returns: []luascript.SurfaceReturn{{Type: "nil"}}},
		},
	}

	first, err := luascript.RenderDefinitions(surfaceA, luascript.DefinitionsOptions{})
	require.NoError(t, err)
	second, err := luascript.RenderDefinitions(surfaceB, luascript.DefinitionsOptions{})
	require.NoError(t, err)
	assert.Equal(t, string(first), string(second))
}

func TestRenderDefinitionsFailClosed(t *testing.T) {
	mobHandle, err := luascript.NewHandleType("Mob", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"hp": func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
		},
	})
	require.NoError(t, err)

	tests := []struct {
		name    string
		surface luascript.HostSurface
		wantErr string
	}{
		{
			name: "missing_parent_field",
			surface: luascript.HostSurface{
				Functions: []luascript.SurfaceFunction{
					{Name: "blackboard.custom.get"},
				},
			},
			wantErr: "does not exist",
		},
		{
			name: "missing_nested_parent_field",
			surface: luascript.HostSurface{
				Fields: []luascript.SurfaceField{
					{Name: "blackboard", Fields: []luascript.SurfaceField{{Name: "tick", Type: "int64"}}},
				},
				Functions: []luascript.SurfaceFunction{
					{Name: "blackboard.custom.get"},
				},
			},
			wantErr: "does not exist",
		},
		{
			name: "nest_under_primitive_field",
			surface: luascript.HostSurface{
				Fields: []luascript.SurfaceField{
					{Name: "tick", Type: "int64"},
				},
				Functions: []luascript.SurfaceFunction{
					{Name: "tick.reset"},
				},
			},
			wantErr: "not a record",
		},
		{
			name: "handle_method_not_on_handle_type",
			surface: luascript.HostSurface{
				Handles: []luascript.SurfaceHandle{
					{
						HandleType: mobHandle,
						Methods: []luascript.SurfaceFunction{
							{Name: "fly"},
						},
					},
				},
			},
			wantErr: "does not exist on handle type",
		},
		{
			name: "handle_name_mismatch",
			surface: luascript.HostSurface{
				Handles: []luascript.SurfaceHandle{
					{
						Name:       "Enemy",
						HandleType: mobHandle,
					},
				},
			},
			wantErr: "does not match HandleType",
		},
		{
			name: "keyword_param_name",
			surface: luascript.HostSurface{
				Functions: []luascript.SurfaceFunction{
					{
						Name:   "log",
						Params: []luascript.SurfaceParam{{Name: "end", Type: "string"}},
					},
				},
			},
			wantErr: "keyword",
		},
		{
			name: "duplicate_class_name",
			surface: luascript.HostSurface{
				Fields: []luascript.SurfaceField{
					{Name: "a", ClassName: "Shared", Fields: []luascript.SurfaceField{{Name: "x", Type: "int32"}}},
					{Name: "b", ClassName: "Shared", Fields: []luascript.SurfaceField{{Name: "y", Type: "int32"}}},
				},
			},
			wantErr: "duplicate",
		},
		{
			name: "fields_on_non_table_type",
			surface: luascript.HostSurface{
				Fields: []luascript.SurfaceField{
					{Name: "bad", Type: "string", Fields: []luascript.SurfaceField{{Name: "x", Type: "int32"}}},
				},
			},
			wantErr: "not a table",
		},
		{
			name: "element_fields_on_non_list_type",
			surface: luascript.HostSurface{
				Fields: []luascript.SurfaceField{
					{Name: "bad", Type: "table", ElementFields: []luascript.SurfaceField{{Name: "x", Type: "int32"}}},
				},
			},
			wantErr: "not a list of tables",
		},
		{
			name: "both_fields_and_element_fields",
			surface: luascript.HostSurface{
				Fields: []luascript.SurfaceField{
					{
						Name:          "bad",
						Fields:        []luascript.SurfaceField{{Name: "x", Type: "int32"}},
						ElementFields: []luascript.SurfaceField{{Name: "y", Type: "int32"}},
					},
				},
			},
			wantErr: "cannot specify both",
		},
		{
			name: "shadow_global_hosting_dotted_function_parent_first",
			surface: luascript.HostSurface{
				Fields: []luascript.SurfaceField{
					{Name: "ctx", Type: "table"},
				},
				Functions: []luascript.SurfaceFunction{
					{Name: "ctx"},
					{Name: "ctx.get"},
				},
			},
			wantErr: "hosts nested functions",
		},
		{
			name: "shadow_global_hosting_dotted_function_child_first",
			surface: luascript.HostSurface{
				Fields: []luascript.SurfaceField{
					{Name: "ctx", Type: "table"},
				},
				Functions: []luascript.SurfaceFunction{
					{Name: "ctx.get"},
					{Name: "ctx"},
				},
			},
			wantErr: "hosts nested functions",
		},
		{
			name: "shadow_nested_field_hosting_dotted_function",
			surface: luascript.HostSurface{
				Fields: []luascript.SurfaceField{
					{Name: "a", Fields: []luascript.SurfaceField{{Name: "b", Type: "table"}}},
				},
				Functions: []luascript.SurfaceFunction{
					{Name: "a.b"},
					{Name: "a.b.c"},
				},
			},
			wantErr: "hosts nested functions",
		},
		{
			name: "multiline_field_type",
			surface: luascript.HostSurface{
				Fields: []luascript.SurfaceField{
					{Name: "cb", Type: "fun(\n): integer"},
				},
			},
			wantErr: "must not contain newlines",
		},
		{
			name: "multiline_param_type",
			surface: luascript.HostSurface{
				Functions: []luascript.SurfaceFunction{
					{
						Name:   "f",
						Params: []luascript.SurfaceParam{{Name: "x", Type: "string\nfoo"}},
					},
				},
			},
			wantErr: "must not contain newlines",
		},
		{
			name: "multiline_return_type",
			surface: luascript.HostSurface{
				Functions: []luascript.SurfaceFunction{
					{
						Name:    "f",
						Returns: []luascript.SurfaceReturn{{Type: "string\r\nfoo"}},
					},
				},
			},
			wantErr: "must not contain newlines",
		},
		{
			name: "variadic_not_last",
			surface: luascript.HostSurface{
				Functions: []luascript.SurfaceFunction{
					{
						Name: "log",
						Params: []luascript.SurfaceParam{
							{Variadic: true, Type: "any"},
							{Name: "tail", Type: "string"},
						},
					},
				},
			},
			wantErr: "variadic parameter must be the last",
		},
		{
			name: "empty_enum_values",
			surface: luascript.HostSurface{
				Enums: []luascript.SurfaceEnum{{Name: "Empty"}},
			},
			wantErr: "at least one value",
		},
		{
			name: "invalid_return_name",
			surface: luascript.HostSurface{
				Functions: []luascript.SurfaceFunction{
					{
						Name:    "f",
						Returns: []luascript.SurfaceReturn{{Name: "bad name", Type: "string"}},
					},
				},
			},
			wantErr: "return #1 name",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := luascript.RenderDefinitions(tc.surface, luascript.DefinitionsOptions{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestRenderDefinitionsTypeMappingsAndOptions(t *testing.T) {
	lazyHandle, err := luascript.NewHandleType("Inventory", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"count": func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
		},
		Index: func(*luascript.HostCall, string) (luascript.Value, error) { return luascript.Nil(), nil },
		IndexInt: func(*luascript.HostCall, int64) (luascript.Value, error) {
			return luascript.Nil(), nil
		},
	})
	require.NoError(t, err)

	surface := luascript.HostSurface{
		Enums: []luascript.SurfaceEnum{
			{Name: "Kind", Values: []string{"item", "weapon"}},
		},
		Handles: []luascript.SurfaceHandle{
			{HandleType: lazyHandle, IndexType: "string"},
		},
		Fields: []luascript.SurfaceField{
			{Name: "log", Type: "function"},
			{Name: "store", Type: "table"},
			{
				Name: "types",
				Fields: []luascript.SurfaceField{
					{Name: "ints", Type: "list<int8 | int16 | int32 | int64 | uint32>"},
					{Name: "mixed", Type: "list<int32 | string>"},
					{Name: "floats", Type: "[]float32"},
					{Name: "dict", Type: "map<string, int32|int64>"},
					{Name: "gomap", Type: "map[string]list<Kind>"},
					{Name: "inv", Type: "Inventory"},
				},
			},
		},
		Functions: []luascript.SurfaceFunction{
			{
				Name: "log",
				Params: []luascript.SurfaceParam{
					{Name: "level", Type: "string?"},
					{Name: "only_nil", Type: "nil", Optional: true},
					{Variadic: true, Type: "any"},
				},
			},
			{
				Name: "store.list",
				Returns: []luascript.SurfaceReturn{
					{
						Type:      "list<table> | nil",
						ClassName: "StoreEntry",
						ElementFields: []luascript.SurfaceField{
							{Name: "key", Type: "string"},
						},
					},
				},
			},
		},
	}

	rendered, err := luascript.RenderDefinitions(surface, luascript.DefinitionsOptions{
		Header:      []string{"Custom header line 1\nCustom header line 2"},
		ClassPrefix: "Host",
	})
	require.NoError(t, err)
	output := string(rendered)

	_, err = luascript.Compile("host.meta.lua", rendered, luascript.CompileOptions{
		MaxSourceBytes: len(rendered) + 1024,
	})
	require.NoError(t, err, "rendered definitions must compile as valid Lua 5.5:\n%s", output)

	assert.Contains(t, output, "-- Custom header line 1\n-- Custom header line 2\n")
	assert.Contains(t, output, "---@alias HostKind\n")
	assert.Contains(t, output, "---@class HostInventory\n")
	assert.Contains(t, output, "---@field [string] any\n")
	assert.Contains(t, output, "---@field [integer] string\n")
	assert.Contains(t, output, "---@field count fun(self: HostInventory, ...: any): ...\n")

	assert.Contains(t, output, "---@class HostTypes\n")
	assert.Contains(t, output, "---@field ints integer[]\n")
	assert.Contains(t, output, "---@field mixed (integer | string)[]\n")
	assert.Contains(t, output, "---@field floats number[]\n")
	assert.Contains(t, output, "---@field dict table<string, integer>\n")
	assert.Contains(t, output, "---@field gomap table<string, HostKind[]>\n")
	assert.Contains(t, output, "---@field inv HostInventory\n")

	// store was declared as bare table and promoted to HostStore by store.list.
	assert.Contains(t, output, "---@class StoreEntry\n")
	assert.Contains(t, output, "---@class HostStore\n")
	assert.Contains(t, output, "---@field list fun(): StoreEntry[] | nil\n")

	// Top-level function shadows top-level leaf field log.
	assert.NotContains(t, output, "log = nil\n")
	assert.Contains(t, output, "---@param level string | nil\n")
	assert.Contains(t, output, "---@param only_nil? nil\n")
	assert.Contains(t, output, "---@param ... any\n")
	assert.Contains(t, output, "function log(level, only_nil, ...) end\n")

	// Empty surface with OmitMetaHeader produces empty output.
	empty, err := luascript.RenderDefinitions(luascript.HostSurface{}, luascript.DefinitionsOptions{
		OmitMetaHeader: true,
	})
	require.NoError(t, err)
	assert.Empty(t, empty)
}

func TestRenderDefinitionsReviewRegressions(t *testing.T) {
	// Live handle method shadows structured field, and non-identifier method key uses bracket syntax.
	mobHandle, err := luascript.NewHandleType("Mob", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"stats":      func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
			"get status": func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
		},
		Index: func(*luascript.HostCall, string) (luascript.Value, error) { return luascript.Nil(), nil },
	})
	require.NoError(t, err)

	surface := luascript.HostSurface{
		Enums: []luascript.SurfaceEnum{
			{Name: "Observed", Values: []string{"ok"}},
		},
		Handles: []luascript.SurfaceHandle{
			{
				HandleType: mobHandle,
				Fields: []luascript.SurfaceField{
					{
						Name:   "stats",
						Fields: []luascript.SurfaceField{{Name: "hp", Type: "int32"}},
					},
				},
			},
		},
		Fields: []luascript.SurfaceField{
			{Name: "callbacks", Type: "list<fun(): string>"},
		},
		Functions: []luascript.SurfaceFunction{
			{
				Name: "observe",
				Returns: []luascript.SurfaceReturn{
					{
						ClassName: "Observed",
						Fields:    []luascript.SurfaceField{{Name: "id", Type: "string"}},
					},
				},
			},
		},
	}

	rendered, err := luascript.RenderDefinitions(surface, luascript.DefinitionsOptions{
		ClassPrefix: "Host",
	})
	require.NoError(t, err)
	output := string(rendered)

	_, err = luascript.Compile("regressions.meta.lua", rendered, luascript.CompileOptions{
		MaxSourceBytes: len(rendered) + 1024,
	})
	require.NoError(t, err, "rendered definitions must compile as valid Lua 5.5:\n%s", output)

	// Enum is prefixed to HostObserved while explicit return class Observed is referenced verbatim.
	assert.Contains(t, output, "---@alias HostObserved\n")
	assert.Contains(t, output, "---@class Observed\n")
	assert.Contains(t, output, "---@return Observed\n")
	assert.NotContains(t, output, "---@return HostObserved\n")

	// Live handle method shadows structured field stats and quotes non-identifier key.
	assert.Contains(t, output, "---@field stats fun(self: HostMob, ...: any): ...\n")
	assert.Contains(t, output, "---@field [\"get status\"] fun(self: HostMob, ...: any): ...\n")
	assert.NotContains(t, output, "---@class HostMobStats\n")

	// List of callbacks parenthesizes the function element type.
	assert.Contains(t, output, "---@type (fun(): string)[]\n")
}

func TestRenderDefinitionsRound2Regressions(t *testing.T) {
	mobHandle, err := luascript.NewHandleType("Mob", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"get/status":      func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
			"get\u00a0status": func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
		},
	})
	require.NoError(t, err)

	surface := luascript.HostSurface{
		Enums: []luascript.SurfaceEnum{
			{Name: "table", Values: []string{"ok"}},
		},
		Handles: []luascript.SurfaceHandle{
			{
				HandleType: mobHandle,
				Methods: []luascript.SurfaceFunction{
					{
						Name: "get/status",
						Returns: []luascript.SurfaceReturn{
							{
								Fields: []luascript.SurfaceField{{Name: "id", Type: "string"}},
							},
						},
					},
				},
			},
		},
		Functions: []luascript.SurfaceFunction{
			{
				Name: "observe",
				Returns: []luascript.SurfaceReturn{
					{
						ClassName: "Observed",
						Fields:    []luascript.SurfaceField{{Name: "id", Type: "string"}},
					},
				},
			},
		},
	}

	rendered, err := luascript.RenderDefinitions(surface, luascript.DefinitionsOptions{
		ClassPrefix: "Host",
	})
	require.NoError(t, err)
	output := string(rendered)

	_, err = luascript.Compile("round2.meta.lua", rendered, luascript.CompileOptions{
		MaxSourceBytes: len(rendered) + 1024,
	})
	require.NoError(t, err, "rendered definitions must compile as valid Lua 5.5:\n%s", output)

	// Enum named "table" must not hijack inferred structured return Observed.
	assert.Contains(t, output, "---@alias HostTable\n")
	assert.Contains(t, output, "---@class Observed\n")
	assert.Contains(t, output, "---@return Observed\n")
	assert.NotContains(t, output, "---@return HostTable\n")

	// Method key with slash generates valid PascalCase return class and bracketed field key.
	assert.Contains(t, output, "---@class HostMobGetStatusResult\n")
	assert.Contains(t, output, "---@field [\"get/status\"] fun(self: HostMob): HostMobGetStatusResult\n")

	// Non-ASCII method key uses Lua braced unicode escape \u{a0}, not Go's \u00a0.
	assert.Contains(t, output, `---@field ["get\u{a0}status"] fun(self: HostMob, ...: any): ...`+"\n")
	assert.NotContains(t, output, `\u00a0`)
}

func TestRenderDefinitionsRound3Regressions(t *testing.T) {
	mobHandle, err := luascript.NewHandleType("Mob", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"can":        func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
			"\u017fcan":  func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
			"get/status": func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
			"get_status": func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
			"\xff":       func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
		},
	})
	require.NoError(t, err)

	surface := luascript.HostSurface{
		Handles: []luascript.SurfaceHandle{
			{
				HandleType: mobHandle,
				Methods: []luascript.SurfaceFunction{
					{
						Name:    "can",
						Returns: []luascript.SurfaceReturn{{Fields: []luascript.SurfaceField{{Name: "a", Type: "bool"}}}},
					},
					{
						Name:    "\u017fcan",
						Returns: []luascript.SurfaceReturn{{Fields: []luascript.SurfaceField{{Name: "b", Type: "bool"}}}},
					},
					{
						Name:    "get/status",
						Returns: []luascript.SurfaceReturn{{Fields: []luascript.SurfaceField{{Name: "c", Type: "string"}}}},
					},
					{
						Name:    "get_status",
						Returns: []luascript.SurfaceReturn{{Fields: []luascript.SurfaceField{{Name: "d", Type: "string"}}}},
					},
				},
			},
		},
	}

	rendered, err := luascript.RenderDefinitions(surface, luascript.DefinitionsOptions{})
	require.NoError(t, err)
	output := string(rendered)

	_, err = luascript.Compile("round3.meta.lua", rendered, luascript.CompileOptions{
		MaxSourceBytes: len(rendered) + 1024,
	})
	require.NoError(t, err, "rendered definitions must compile as valid Lua 5.5:\n%s", output)

	// Distinct methods produce distinct inferred return classes without collision.
	assert.Contains(t, output, "---@class MobCanResult\n")
	assert.Contains(t, output, "---@class MobScanResult\n")
	assert.Contains(t, output, "---@class MobGetStatusResult\n")
	assert.Contains(t, output, "---@class MobGetStatusResult2\n")

	// Arbitrary raw byte method key "\xff" is preserved as \xff, not U+FFFD.
	assert.Contains(t, output, `---@field ["\xff"] fun(self: Mob, ...: any): ...`+"\n")
	assert.NotContains(t, output, `\u{fffd}`)
}

func TestRenderDefinitionsInferredFieldDisambiguation(t *testing.T) {
	mobHandle, err := luascript.NewHandleType("Mob", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"scan":      func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
			"\u017fcan": func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
		},
	})
	require.NoError(t, err)

	surface := luascript.HostSurface{
		Handles: []luascript.SurfaceHandle{
			{
				HandleType: mobHandle,
				Methods: []luascript.SurfaceFunction{
					{
						Name:    "scan",
						Returns: []luascript.SurfaceReturn{{Fields: []luascript.SurfaceField{{Name: "a", Type: "bool"}}}},
					},
					{
						Name:    "\u017fcan",
						Returns: []luascript.SurfaceReturn{{Fields: []luascript.SurfaceField{{Name: "b", Type: "bool"}}}},
					},
				},
			},
		},
		Fields: []luascript.SurfaceField{
			{
				Name:   "mob_scan_result2",
				Fields: []luascript.SurfaceField{{Name: "x", Type: "int32"}},
			},
		},
	}

	rendered, err := luascript.RenderDefinitions(surface, luascript.DefinitionsOptions{})
	require.NoError(t, err)
	output := string(rendered)

	_, err = luascript.Compile("disambiguate.meta.lua", rendered, luascript.CompileOptions{
		MaxSourceBytes: len(rendered) + 1024,
	})
	require.NoError(t, err, "rendered definitions must compile as valid Lua 5.5:\n%s", output)

	assert.Contains(t, output, "---@class MobScanResult\n")
	assert.Contains(t, output, "---@class MobScanResult2\n")
	assert.Contains(t, output, "---@class MobScanResult22\n")
	assert.Contains(t, output, "---@type MobScanResult22\nmob_scan_result2 = {}\n")
}

func TestRenderDefinitionsDottedNamesSelflessFunctionsAndMetaName(t *testing.T) {
	liveHandle, err := luascript.NewHandleType("MyHost.LiveHandle", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"bound_emit": func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
			"colon_ping": func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
		},
	})
	require.NoError(t, err)

	surface := luascript.HostSurface{
		Enums: []luascript.SurfaceEnum{
			{
				Name:        "MyHost.Decision",
				Description: "Leaf tick result.",
				Values:      []string{"success", "failure", "running"},
			},
		},
		Handles: []luascript.SurfaceHandle{
			{
				Name:        "Context",
				ClassName:   "MyHost.Context",
				Description: "Injected leaf context.",
				Fields: []luascript.SurfaceField{
					{Name: "tick", Type: "int64"},
					{
						Name:      "blackboard",
						ClassName: "MyHost.Blackboard",
						Fields: []luascript.SurfaceField{
							{Name: "get", Type: "any"},
							{Name: "count", Type: "int32"},
						},
					},
				},
				Methods: []luascript.SurfaceFunction{
					{
						Name:    "colon_call",
						Params:  []luascript.SurfaceParam{{Name: "flag", Type: "bool"}},
						Returns: []luascript.SurfaceReturn{{Type: "MyHost.Decision"}},
					},
				},
				Functions: []luascript.SurfaceFunction{
					{
						Name:        "emit",
						Description: "Emit an event.",
						Params:      []luascript.SurfaceParam{{Name: "name", Type: "string"}},
						Returns:     []luascript.SurfaceReturn{{Type: "bool"}},
					},
					{
						Name:   "observe",
						Params: []luascript.SurfaceParam{{Name: "ref", Type: "string"}},
						Returns: []luascript.SurfaceReturn{
							{
								Type:      "table | nil",
								ClassName: "MyHost.Observed",
								Fields:    []luascript.SurfaceField{{Name: "id", Type: "string"}},
							},
						},
					},
					{
						Name:    "blackboard.get",
						Params:  []luascript.SurfaceParam{{Name: "key", Type: "string"}},
						Returns: []luascript.SurfaceReturn{{Type: "any"}},
					},
				},
			},
			{
				HandleType: liveHandle,
				Functions: []luascript.SurfaceFunction{
					{
						Name:    "bound_emit",
						Params:  []luascript.SurfaceParam{{Name: "event", Type: "string"}},
						Returns: []luascript.SurfaceReturn{{Type: "bool"}},
					},
				},
			},
		},
	}

	rendered, err := luascript.RenderDefinitions(surface, luascript.DefinitionsOptions{
		MetaName: "_",
	})
	require.NoError(t, err)
	output := string(rendered)

	_, err = luascript.Compile("dotted.meta.lua", rendered, luascript.CompileOptions{
		MaxSourceBytes: len(rendered) + 1024,
	})
	require.NoError(t, err, "rendered definitions must compile as valid Lua 5.5:\n%s", output)

	assert.True(t, len(output) >= len("---@meta _\n\n") && output[:len("---@meta _\n\n")] == "---@meta _\n\n")
	assert.Contains(t, output, "---@alias MyHost.Decision\n")

	// Nested classes emitted before enclosing dotted handle class; no spurious global emitted.
	blackboardPos := indexOf(t, output, "---@class MyHost.Blackboard\n")
	observedPos := indexOf(t, output, "---@class MyHost.Observed\n")
	contextPos := indexOf(t, output, "---@class MyHost.Context\n")
	assert.Less(t, blackboardPos, contextPos)
	assert.Less(t, observedPos, contextPos)
	assert.NotContains(t, output, "Context = {}")
	assert.NotContains(t, output, "blackboard = {}")

	// Dotted handle methods have self, handle functions do not.
	assert.Contains(t, output, "---@field colon_call fun(self: MyHost.Context, flag: boolean): MyHost.Decision\n")
	assert.Contains(t, output, "---@field emit fun(name: string): boolean # Emit an event.\n")
	assert.Contains(t, output, "---@field observe fun(ref: string): MyHost.Observed | nil\n")
	assert.Contains(t, output, "---@field blackboard MyHost.Blackboard\n")
	assert.Contains(t, output, "---@field get fun(key: string): any\n")
	assert.NotContains(t, output, "---@field get any\n")

	// Live HandleType with dotted name: bound_emit uses Functions (no self) and is not duplicated as untyped method.
	assert.Contains(t, output, "---@class MyHost.LiveHandle\n")
	assert.Contains(t, output, "---@field bound_emit fun(event: string): boolean\n")
	assert.NotContains(t, output, "---@field bound_emit fun(self: MyHost.LiveHandle")
	assert.Contains(t, output, "---@field colon_ping fun(self: MyHost.LiveHandle, ...: any): ...\n")
}

func TestRenderDefinitionsDottedClassPrefix(t *testing.T) {
	surface := luascript.HostSurface{
		Enums: []luascript.SurfaceEnum{
			{Name: "Decision", Values: []string{"ok"}},
		},
		Handles: []luascript.SurfaceHandle{
			{
				Name: "Context",
				Fields: []luascript.SurfaceField{
					{Name: "state", Fields: []luascript.SurfaceField{{Name: "hp", Type: "int32"}}},
				},
				Functions: []luascript.SurfaceFunction{
					{
						Name:    "inspect",
						Returns: []luascript.SurfaceReturn{{Fields: []luascript.SurfaceField{{Name: "ok", Type: "bool"}}}},
					},
				},
			},
		},
	}

	rendered, err := luascript.RenderDefinitions(surface, luascript.DefinitionsOptions{
		ClassPrefix: "MyHost.",
	})
	require.NoError(t, err)
	output := string(rendered)

	_, err = luascript.Compile("prefix.meta.lua", rendered, luascript.CompileOptions{
		MaxSourceBytes: len(rendered) + 1024,
	})
	require.NoError(t, err, "rendered definitions must compile as valid Lua 5.5:\n%s", output)

	assert.Contains(t, output, "---@alias MyHost.Decision\n")
	assert.Contains(t, output, "---@class MyHost.Context\n")
	assert.Contains(t, output, "---@class MyHost.ContextState\n")
	assert.Contains(t, output, "---@class MyHost.ContextInspectResult\n")
}

func TestRenderDefinitionsDottedReviewRegressions(t *testing.T) {
	// Live handle with a literal dotted method key alongside a separate blackboard record field.
	liveHandle, err := luascript.NewHandleType("MyHost._3D", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"blackboard.get": func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
		},
		Index: func(*luascript.HostCall, string) (luascript.Value, error) { return luascript.Nil(), nil },
	})
	require.NoError(t, err)

	surface := luascript.HostSurface{
		Enums: []luascript.SurfaceEnum{
			{Name: "MyHost._3DMode", Values: []string{"enabled"}},
		},
		Handles: []luascript.SurfaceHandle{
			{
				HandleType: liveHandle,
				Fields: []luascript.SurfaceField{
					{Name: "blackboard", Type: "table"},
				},
				Methods: []luascript.SurfaceFunction{
					{
						Name:    "blackboard.get",
						Returns: []luascript.SurfaceReturn{{Type: "string"}},
					},
				},
				Functions: []luascript.SurfaceFunction{
					{
						Name:    "blackboard.get",
						Params:  []luascript.SurfaceParam{{Name: "key", Type: "string"}},
						Returns: []luascript.SurfaceReturn{{Type: "integer"}},
					},
				},
			},
		},
		Fields: []luascript.SurfaceField{
			{Name: "_3d", Fields: []luascript.SurfaceField{{Name: "x", Type: "int32"}}},
		},
	}

	rendered, err := luascript.RenderDefinitions(surface, luascript.DefinitionsOptions{})
	require.NoError(t, err)
	output := string(rendered)

	_, err = luascript.Compile("dotted_regressions.meta.lua", rendered, luascript.CompileOptions{
		MaxSourceBytes: len(rendered) + 1024,
	})
	require.NoError(t, err, "rendered definitions must compile as valid Lua 5.5:\n%s", output)

	assert.Contains(t, output, "---@alias MyHost._3DMode\n")
	assert.Contains(t, output, "---@class MyHost._3D\n")
	assert.Contains(t, output, "---@class MyHost._3DBlackboard\n")
	assert.Contains(t, output, `---@field ["blackboard.get"] fun(self: MyHost._3D): string`+"\n")
	assert.Contains(t, output, "---@field get fun(key: string): integer\n")
	assert.Contains(t, output, "---@class _3d\n")

	// Scalar field with same prefix must not block a literal dotted live method in Functions.
	scalarHandle, err := luascript.NewHandleType("Context", luascript.HandleTypeOptions{
		Methods: map[string]luascript.HostFunc{
			"blackboard.get": func(*luascript.HostCall) ([]luascript.Value, error) { return nil, nil },
		},
		Index: func(*luascript.HostCall, string) (luascript.Value, error) { return luascript.Nil(), nil },
	})
	require.NoError(t, err)

	scalarRendered, err := luascript.RenderDefinitions(luascript.HostSurface{
		Handles: []luascript.SurfaceHandle{
			{
				HandleType: scalarHandle,
				Fields:     []luascript.SurfaceField{{Name: "blackboard", Type: "string"}},
				Functions: []luascript.SurfaceFunction{
					{
						Name:    "blackboard.get",
						Returns: []luascript.SurfaceReturn{{Type: "boolean"}},
					},
				},
			},
		},
	}, luascript.DefinitionsOptions{})
	require.NoError(t, err)
	scalarOutput := string(scalarRendered)
	assert.Contains(t, scalarOutput, "---@field blackboard string\n")
	assert.Contains(t, scalarOutput, `---@field ["blackboard.get"] fun(): boolean`+"\n")
}

func TestRenderDefinitionsNullableVsOptionalParams(t *testing.T) {
	surface := luascript.HostSurface{
		Handles: []luascript.SurfaceHandle{
			{
				Name:      "State",
				ClassName: "BT.State",
				Functions: []luascript.SurfaceFunction{
					{
						Name: "set_union",
						Params: []luascript.SurfaceParam{
							{Name: "key", Type: "string"},
							{Name: "value", Type: "boolean|integer|number|string|nil"},
						},
						Returns: []luascript.SurfaceReturn{{Type: "bool"}},
					},
					{
						Name: "set_flag",
						Params: []luascript.SurfaceParam{
							{Name: "key", Type: "string"},
							{Name: "value", Type: "boolean|integer|number|string", Nullable: true},
						},
						Returns: []luascript.SurfaceReturn{{Type: "bool"}},
					},
					{
						Name: "set_prefix_nil",
						Params: []luascript.SurfaceParam{
							{Name: "value", Type: "nil | string"},
						},
					},
					{
						Name: "set_optional",
						Params: []luascript.SurfaceParam{
							{Name: "value", Type: "string", Optional: true},
						},
					},
					{
						Name: "set_optional_union",
						Params: []luascript.SurfaceParam{
							{Name: "value", Type: "string | nil", Optional: true},
						},
					},
					{
						Name: "set_optional_and_nullable",
						Params: []luascript.SurfaceParam{
							{Name: "value", Type: "string", Optional: true, Nullable: true},
						},
					},
					{
						Name: "set_optional_and_nullable_dedup",
						Params: []luascript.SurfaceParam{
							{Name: "value", Type: "string | nil", Optional: true, Nullable: true},
						},
					},
					{
						Name: "set_empty_nullable",
						Params: []luascript.SurfaceParam{
							{Name: "value", Nullable: true},
							{Variadic: true, Type: "string", Nullable: true},
						},
					},
					{
						Name: "set_callback_and_optional_variadic",
						Params: []luascript.SurfaceParam{
							{Name: "cb", Type: "fun(): string", Nullable: true},
							{Variadic: true, Type: "string", Optional: true, Nullable: true},
						},
					},
					{
						Name: "get_nullable_callback",
						Returns: []luascript.SurfaceReturn{
							{Type: "fun()", Nullable: true},
						},
					},
				},
			},
		},
		Functions: []luascript.SurfaceFunction{
			{
				Name: "write",
				Params: []luascript.SurfaceParam{
					{Name: "key", Type: "string"},
					{Name: "value", Type: "boolean | integer | string", Nullable: true},
					{Name: "tag", Type: "string", Optional: true},
					{Name: "meta", Type: "table", Optional: true, Nullable: true},
					{Name: "cb", Type: "fun(): string", Nullable: true},
					{Name: "table_cb", Type: "fun(): {value: string | boolean}"},
					{Variadic: true, Type: "integer", Optional: true, Nullable: true},
				},
			},
		},
		Fields: []luascript.SurfaceField{
			{
				Name:   "settings",
				Type:   "[[{]] | table",
				Fields: []luascript.SurfaceField{{Name: "value", Type: "string"}},
			},
			{
				Name:   "indexed",
				Type:   "map[[2]int]string | table",
				Fields: []luascript.SurfaceField{{Name: "value", Type: "string"}},
			},
		},
	}

	rendered, err := luascript.RenderDefinitions(surface, luascript.DefinitionsOptions{})
	require.NoError(t, err)
	output := string(rendered)

	_, err = luascript.Compile("nullable_params.meta.lua", rendered, luascript.CompileOptions{
		MaxSourceBytes: len(rendered) + 1024,
	})
	require.NoError(t, err, "rendered definitions must compile as valid Lua 5.5:\n%s", output)

	// Handle functions: nullable renders | nil without ?, optional renders ?, both compose.
	assert.Contains(t, output, "---@field set_union fun(key: string, value: boolean | integer | number | string | nil): boolean\n")
	assert.Contains(t, output, "---@field set_flag fun(key: string, value: boolean | integer | number | string | nil): boolean\n")
	assert.Contains(t, output, "---@field set_prefix_nil fun(value: nil | string)\n")
	assert.Contains(t, output, "---@field set_optional fun(value?: string)\n")
	assert.Contains(t, output, "---@field set_optional_union fun(value?: string)\n")
	assert.Contains(t, output, "---@field set_optional_and_nullable fun(value?: string | nil)\n")
	assert.Contains(t, output, "---@field set_optional_and_nullable_dedup fun(value?: string | nil)\n")
	assert.Contains(t, output, "---@field set_empty_nullable fun(value: any | nil, ...: string | nil)\n")
	assert.Contains(t, output, "---@field set_callback_and_optional_variadic fun(cb: (fun(): string) | nil, ...?: string | nil)\n")
	assert.Contains(t, output, "---@field get_nullable_callback fun(): ((fun()) | nil)\n")

	// Global function annotations mirror the same distinction.
	assert.Contains(t, output, "---@param key string\n")
	assert.Contains(t, output, "---@param value boolean | integer | string | nil\n")
	assert.Contains(t, output, "---@param tag? string\n")
	assert.Contains(t, output, "---@param meta? table | nil\n")
	assert.Contains(t, output, "---@param cb (fun(): string) | nil\n")
	assert.Contains(t, output, "---@param table_cb fun(): {value: string | boolean}\n")
	assert.Contains(t, output, "---@param ...? integer | nil\n")
	assert.Contains(t, output, "function write(key, value, tag, meta, cb, table_cb, ...) end\n")

	// Brace inside Lua long string literal does not suppress top-level union separator,
	// and Go map with array key is not mistaken for a Lua long string literal.
	assert.Contains(t, output, "---@class Settings\n")
	assert.Contains(t, output, "---@type [[{]] | Settings\n")
	assert.Contains(t, output, "---@class Indexed\n")
	assert.Contains(t, output, "---@type table<[2]int, string> | Indexed\n")
}

func TestRenderDefinitionsDottedAndSelflessValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		surface luascript.HostSurface
		options luascript.DefinitionsOptions
		wantErr string
	}{
		{
			name: "leading_dot_class_name",
			surface: luascript.HostSurface{
				Handles: []luascript.SurfaceHandle{{Name: "ctx", ClassName: ".MyHost.Context"}},
			},
			wantErr: "leading, trailing, or consecutive dots",
		},
		{
			name: "trailing_dot_class_name",
			surface: luascript.HostSurface{
				Handles: []luascript.SurfaceHandle{{Name: "ctx", ClassName: "MyHost.Context."}},
			},
			wantErr: "leading, trailing, or consecutive dots",
		},
		{
			name: "doubled_dot_class_name",
			surface: luascript.HostSurface{
				Handles: []luascript.SurfaceHandle{{Name: "ctx", ClassName: "MyHost..Context"}},
			},
			wantErr: "leading, trailing, or consecutive dots",
		},
		{
			name: "digit_segment_class_name",
			surface: luascript.HostSurface{
				Handles: []luascript.SurfaceHandle{{Name: "ctx", ClassName: "MyHost.123"}},
			},
			wantErr: "ASCII letter or underscore",
		},
		{
			name: "invalid_class_prefix_dot_only",
			options: luascript.DefinitionsOptions{
				ClassPrefix: ".",
			},
			wantErr: "invalid class prefix",
		},
		{
			name: "invalid_class_prefix_double_dot",
			options: luascript.DefinitionsOptions{
				ClassPrefix: "MyHost..",
			},
			wantErr: "invalid class prefix",
		},
		{
			name: "invalid_meta_name_space",
			options: luascript.DefinitionsOptions{
				MetaName: "bad name",
			},
			wantErr: "invalid meta name",
		},
		{
			name: "invalid_meta_name_newline_even_when_omitted",
			options: luascript.DefinitionsOptions{
				MetaName:       "_\nfoo",
				OmitMetaHeader: true,
			},
			wantErr: "invalid meta name",
		},
		{
			name: "duplicate_handle_method_and_function",
			surface: luascript.HostSurface{
				Handles: []luascript.SurfaceHandle{
					{
						Name:      "Context",
						Methods:   []luascript.SurfaceFunction{{Name: "emit"}},
						Functions: []luascript.SurfaceFunction{{Name: "emit"}},
					},
				},
			},
			wantErr: "duplicate function",
		},
		{
			name: "duplicate_handle_function",
			surface: luascript.HostSurface{
				Handles: []luascript.SurfaceHandle{
					{
						Name: "Context",
						Functions: []luascript.SurfaceFunction{
							{Name: "emit"},
							{Name: "emit"},
						},
					},
				},
			},
			wantErr: "duplicate function",
		},
		{
			name: "handle_dotted_function_missing_parent",
			surface: luascript.HostSurface{
				Handles: []luascript.SurfaceHandle{
					{
						Name:      "Context",
						Functions: []luascript.SurfaceFunction{{Name: "missing.get"}},
					},
				},
			},
			wantErr: "does not exist",
		},
		{
			name: "handle_function_shadows_field_with_nested_function",
			surface: luascript.HostSurface{
				Handles: []luascript.SurfaceHandle{
					{
						Name:   "Context",
						Fields: []luascript.SurfaceField{{Name: "bb", Type: "table"}},
						Functions: []luascript.SurfaceFunction{
							{Name: "bb"},
							{Name: "bb.get"},
						},
					},
				},
			},
			wantErr: "hosts nested functions",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := luascript.RenderDefinitions(tc.surface, tc.options)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func indexOf(t *testing.T, haystack, needle string) int {
	t.Helper()
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	t.Fatalf("expected %q to appear in output:\n%s", needle, haystack)
	return -1
}
