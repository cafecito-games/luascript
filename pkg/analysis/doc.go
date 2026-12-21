// Package analysis is the editor-facing analysis surface of LuaScript: the
// contracts a host and an editor supply, and the read-only views built from
// them. Nothing here executes Lua, reads a file the caller did not hand over,
// or changes what the runtime provides.
//
// # Profiles
//
// A [Profile] declares a host's API: symbol sets, globals, named object types
// with fields and methods, the entries a chunk may define, compile options and
// the builtins to hide from analysis. It is static for a server session. A Go
// host builds the value directly; the stock binary reads the same contract as
// JSON. Both paths converge on [ValidateProfile], which yields an immutable
// [ValidatedProfile]:
//
//	profile, err := analysis.LoadProfile(data)        // JSON
//	profile, err := analysis.ValidateProfile(declared) // Go value
//
// [DefaultProfile] is the profile used when a host supplies none: the live
// sandbox, default compile options and no host declarations.
//
// A host that already describes its API as a [luascript.HostSurface] can call
// [ProfileFromHostSurface] to convert the declarations version 1 represents
// exactly. Everything else is rejected with a path into the surface. The
// typed profile stays the authoritative interface: the conversion is opt-in,
// infers no policy, and its result is validated again after it is enriched.
//
// # Document contexts
//
// A [DocumentContext] is the per-document state an editor owns: the active
// condition values, each symbol set's members and extra fields at a field
// path. A context only has meaning against a profile, so it is validated by
// [ValidatedProfile.ValidateContext] into an immutable [ValidatedContext].
//
// # Fail-closed readers
//
// Profile and context each carry an integer schema_version, currently 1,
// independent of the LuaScript release. The readers reject, with a
// [ValidationError] naming a path and a reason: unsupported versions, unknown
// fields, duplicate keys, trailing content, invalid UTF-8, conflicting names,
// dangling type and set references, invalid field paths, unknown exclusions
// and input over [MaxProfileBytes], [MaxDocumentContextBytes] or
// [MaxNestingDepth]. A rejected input yields no value, so a caller cannot
// continue with a broader contract than the one it was given. Validation
// visits names in sorted order, so identical input always reports the same
// first defect.
//
// Parsing checks shape and validation checks meaning. Go declarations skip
// parsing and pass through the same validation, which is what keeps the two
// forms equivalent.
//
// [ProfileSchema] and [DocumentContextSchema] return the published JSON
// Schemas. They describe shape; rules that depend on other declarations or on
// the live sandbox are enforced by validation alone.
//
// # Sandbox catalog
//
// [LiveCatalog] enumerates the globals and library members of the sandbox from
// the same standard library bundle a VM runs with, and attaches the
// documentation that the LuaLS exports of the CLI render. A profile's
// sandbox.exclude list narrows that catalog for analysis only:
// [ValidatedProfile.Sandbox] omits the excluded entries, while [LiveCatalog]
// and the runtime are unchanged. Hosts enforce their own runtime restrictions.
package analysis
