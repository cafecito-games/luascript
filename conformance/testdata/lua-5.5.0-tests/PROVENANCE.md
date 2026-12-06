# Provenance

The `*.lua` files in this directory are the official Lua 5.5.0 test suite,
copied verbatim and unmodified.

- Source: <https://www.lua.org/tests/lua-5.5.0-tests.tar.gz>
- SHA-256 of the archive: `5e47bbfad7db2965d69580e918ee64edeb8d8d32de404b8dae9ce5c6d76a1472`
- Retrieved: 2026-12-05
- Copyright: Lua.org, PUC-Rio, under the MIT license (see the notice at the top
  of each file and <https://www.lua.org/license.html>)

The archive's `libs/` directory holds C sources for the suite's dynamic-library
tests and is not copied here, because `luascript` has no C API.

Do not edit these files. The runner in this package adapts the *environment*
the files run in, never the files themselves, so that what passes is a
statement about the official suite rather than about a local fork of it.
