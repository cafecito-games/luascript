# Changelog

## [Unreleased]

### Added
- `pkg/analysis` with the version 1 host profile and document context models (`Profile`, `DocumentContext`, `Type`, `When`), strict bounded JSON readers (`LoadProfile`, `ReadProfile`, `ValidatedProfile.LoadContext`) that reject unsupported versions, unknown fields, duplicate keys, trailing content, conflicting names, dangling references, invalid field paths, and unknown sandbox exclusions with a `ValidationError` path and reason, and the equivalent `ValidateProfile` / `ValidateContext` entry points for Go declarations.
- `analysis.LiveCatalog()`, the sandbox catalog shared by `luascript describe` and editor tooling. A profile's `sandbox.exclude` narrows `ValidatedProfile.Sandbox()` for analysis only; the runtime and `describe --json` are unchanged.
- `luascript describe --profile-schema`, `--context-schema`, and `--default-profile`, plus the published JSON Schemas in `pkg/analysis/schemas` and a standalone example profile and context in `pkg/analysis/examples`.
- `VM.Pin(value Value) (PinnedValue, error)` and `PinnedValue` (`type PinnedValue = Value`) to pre-convert immutable host values (`FrozenTable`, `FrozenList`, `Func`, primitives, and `HandleType` metatables) once per VM and reuse them across calls and `VM.Reset`. Pinned structures allocate deterministic object IDs from the reserved pre-call space, remain allocated for the lifetime of the VM, and charge a deterministic synthetic execution-unit and memory fee on first reference per call so `Usage` remains call-local and comparable to unpinned calls.
- `ErrNotPinnable` sentinel error returned when attempting to pin mutable `Table`/`List` values or handle values nested inside a pinned container.
- `BenchmarkUzirLeafTickShape` covering unpinned closure tables, pinned frozen callback tables, and pinned handle-method dispatch.

### Performance
- Reusable `HandleType` metatables and the shared read-only `__newindex` function are now cached for the lifetime of the VM with persistent pre-call object IDs and per-call first-reference quota accounting, avoiding per-call metatable and method-table reconstruction while preserving deterministic object IDs and identical per-call `Usage`.
