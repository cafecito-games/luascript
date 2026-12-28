# Converting a `HostSurface` into a version 1 profile

`analysis.ProfileFromHostSurface` converts the part of a
`luascript.HostSurface` that a version 1 [host profile](design/language-server.md#profile-v1)
represents exactly. It exists so that a Go host that already describes its API
for the LuaLS renderer does not declare the same fields and methods twice.

```go
profile, err := analysis.ProfileFromHostSurface(surface)
```

The typed profile is the authoritative interface. The conversion is an
explicit call in Go: no profile is derived from a surface on load, and the CLI
has no equivalent. `HostSurface`, `RenderDefinitions`, and `luascript describe`
behave as before.

## When to author the profile directly

Write `analysis.Profile` values, or the JSON form, yourself when:

- you are starting a new integration. A surface carries less than a profile, so
  there is nothing to gain from writing one first.
- the API needs anything in [What is never inferred](#what-is-never-inferred).
  A converted profile can be enriched, but a type that should be a symbol has
  to be rewritten by hand either way.
- the surface relies on forms listed under [Rejected forms](#rejected-forms).
  The conversion does not approximate them, so the surface would have to be
  rewritten to the subset first.

## Mapping

| `HostSurface` declaration | Version 1 profile |
| --- | --- |
| `Fields[i]` with `Name`, `Type` | `globals.<Name>` with that type |
| `Functions[i]` with `Name`, `Params`, `Returns` | `globals.<Name>` with a function type |
| `Handles[i]` | `types.<Name>`. The name is `Name`, or the name of `HandleType` when `Name` is empty. |
| `Handles[i].Fields[j]` | `types.<Name>.fields.<field>` |
| `Handles[i].Methods[j]` | `types.<Name>.methods.<method>`: called with a colon, `self` implicit and not listed in `params` |
| `Handles[i].Functions[j]` | `types.<Name>.fields.<function>` with a function type: called with a dot, no implicit `self` |
| `Type` of `nil`, `boolean`, `integer`, `number`, `string` | the primitive of the same name |
| `Type` equal to the name of a handle in the same surface | that named type. Order does not matter, and a handle may refer to itself. |
| `SurfaceField.Optional` | `{"optional": T}` |
| `SurfaceParam.Optional` | `"optional": true` on the parameter: the caller may omit it |
| `SurfaceParam.Nullable` | `{"optional": T}` as the parameter type: the caller may pass `nil` |
| `SurfaceParam.Optional` and `Nullable` | both of the above |
| `SurfaceParam.Variadic` | `"variadic": true`. The parameter needs a `Name`, which the LuaLS renderer ignores. |
| `SurfaceReturn.Nullable` | `{"optional": T}` |
| `Returns` | `returns`, in the same order |
| `Description` of a field or function | `documentation` of the global, field, or method |

The result has `schema_version` 1, default compile options, the full live
sandbox, and no symbol sets, key sets or entry contract.

## Rejected forms

Each of these fails the whole conversion. Nothing is widened to a broader
type, and nothing is left out of the result.

| Form | Why |
| --- | --- |
| An empty `Type` | The LuaLS renderer reads it as `any`. Conversion requires an explicit type. |
| `any`, `unknown`, `value`, `interface{}` | Declare [dynamic values](design/language-server.md#string-keys-and-dynamic-values) in the profile with `analysis.DynamicType()`. Use `analysis.OptionalType(analysis.DynamicType())` to include `nil`. |
| `table`, `object`, `record`, `userdata`, `handle`, `thread`, `coroutine` | Not a typed value. Declare a handle and refer to it by name. |
| `list<T>`, `array<T>`, `[]T`, `T[]` | Conversion does not parse list types. Declare `{"list": T}` directly in the profile. |
| `map<K, V>`, `table<K, V>`, `map[K]V` | Version 1 has no map type. |
| `A \| B`, `T?` | Type strings are matched by exact name, not parsed. Use `Optional` or `Nullable` for `nil`. |
| `fun(...)`, `function`, `func` | Declare the function with typed `Params` and `Returns`. |
| `int`, `bool`, `float64`, other aliases, or different case or spacing | Only the exact primitive names convert. The error names the one to write. |
| A quoted literal such as `"easy"` | Conversion does not parse quoted type strings. Declare `analysis.LiteralType("easy")` in the profile. |
| `Enums`, and a `Type` naming one | Declare a [union of string literals](design/language-server.md#exact-strings-and-finite-choices) in the typed API or JSON. Conversion does not infer these choices or turn them into opaque symbols. |
| A name that is not a declared handle | An unresolved reference. |
| `Fields` or `ClassName` on a field or return | An inline record has no named type. Declare a handle. |
| `ElementFields` on a field or return | Conversion does not synthesize an element type. Declare a named object and a list of it in the profile. |
| A dotted function name such as `blackboard.get` | It attaches to an inline record. Declare the function on a handle. |
| `SurfaceHandle.IndexType` | Conversion does not map handle indexing to profile types. |
| `SurfaceHandle.ClassName` different from the handle name | It renames the LuaLS class only. References use the handle name. |
| `SurfaceHandle.Description`, `SurfaceParam.Description`, `SurfaceReturn.Name`, `SurfaceReturn.Description` | A profile has nowhere to keep them. |
| An explicit `self` parameter on a method | Methods receive `self` implicitly. |
| A variadic parameter with no `Name`, or one that is also `Optional` | A profile parameter is named, and a variadic one is never optional. |
| A required parameter after an optional one, or a variadic parameter before the end | Not a valid profile signature. |
| Two globals of one name, including a function that shadows a field | One global per name. |
| A handle field, method, or function sharing a name on one handle | A field and a method never share a name. |
| A global named like a sandbox global, or a handle named like a primitive | Reserved. |
| A name that is not a Lua identifier or is a keyword, including a dotted handle name | Scripts could not write it. |

### Live handle types

A `SurfaceHandle.HandleType` is read for its name and method names only. Its
callbacks are never invoked. The conversion fails when:

- `Name` is set and differs from the live type's name;
- `Methods` or `Functions` names a member the live type does not register as
  a method;
- the live type registers a method that neither `Methods` nor `Functions`
  declares. The LuaLS renderer gives such a method an untyped signature, which
  a profile cannot express, so it is rejected rather than dropped.

`Index`, `IndexInt`, `Len`, and `Iterate` callbacks are not visible to the
conversion. Data fields they serve appear in the profile only when `Fields`
declares them, and a function-valued member served only by `Index` cannot be
verified, so declare it in a profile directly. A defect in a name the live
type supplies is reported at `handle_type`.

## Errors

A failure returns the zero `Profile` and a `*analysis.ValidationError`:

```
host surface: $.handles[1].methods[0].params[2].type: type "int" is not an exact primitive name; write "integer"
```

`Document` is `host surface`. `Path` follows the surface's JSON field names
(`fields`, `functions`, `enums`, `handles`, `methods`, `params`, `returns`,
`type`, `class_name`, `index_type`, `element_fields`), plus `handle_type` for
the live handle type. Handle names are checked first, then global fields,
global functions, the members of each handle, and unreferenced enums, each in
input order. The same surface always reports the same first defect.

The assembled profile passes through `ValidateProfile` before it is returned.
A defect only that step can see, such as more than `MaxTypeExpressions` type
expressions, is reported with `Document` `profile` and a profile path.

## What is never inferred

The conversion states only what the surface states. Add these to the returned
profile yourself:

- exact strings and unions of literal choices;
- symbol sets and `set` or `symbol` types;
- `when` conditions and `effects` tags;
- `summary` and `signature` display text;
- `compile` options, `sandbox.modules` and `sandbox.exclude`;
- the `chunk` entry contract.

The returned profile is plain data that shares no memory with the surface.
After changing it, call `analysis.ValidateProfile` again. That call also
yields the `ValidatedProfile` that analysis consumes. Note that a profile
with `compile.reserved_global` set rejects the name `global`, which the
conversion accepts.
