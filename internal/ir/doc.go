// Package ir defines the intermediate representation produced by the AST
// compiler and consumed by the bytecode generator in internal/ircomp.
//
// # Pass Invariants
//
// Every optimisation pass ([Pass]) transforms a function's [Code] while
// preserving observable Lua semantics and may rely on the following invariants:
//
//   - Register non-reuse: the AST compiler never reuses an IR register for an
//     unrelated purpose within a function. Each register refers to a single
//     local, upvalue, or temporary throughout the function, so whole-function
//     read and write counts are exact.
//   - Advisory lifetime hints: [TakeRegister] and [ReleaseRegister] markers are
//     discarded and recomputed from liveness by internal/ircomp. Passes may
//     extend or shorten register lifetimes without updating those markers.
//   - Cells and boxes: locals captured by closures and upvalues are marked with
//     RegData.IsCell. Prior to [LowerCells], instructions read and write cell
//     registers directly; [LowerCells] lowers cell accesses into [NewBox],
//     [Load], and [Store] instructions so that every other instruction operates
//     on plain registers. [MkClosure] always captures the box register itself.
//   - Fixed registers: [Optimise] runs markFixed across the whole chunk before
//     any pass, setting RegData.IsFixed on registers whose value cannot change
//     once observed (unless cleared by [ClearReg]). Passes may read a fixed
//     cell later than its original read site, and a fixed upvalue that is only
//     read is loaded once when the frame is created. (The Lua manual permits
//     compilers to assume locals and upvalues are not mutated externally via
//     the debug library.)
//   - Call protocol: non-tail [Call] instructions resume at the following
//     instruction via continuations and are not CFG edges; tail [Call]
//     instructions leave the function. A call reads its callee and listed
//     arguments at the call instruction.
//   - Control-flow graph: [Graph] partitions instructions into basic blocks at
//     labels and control-flow terminators, and identifies loops as strongly
//     connected components so multi-entry goto loops are represented without
//     assuming single-header natural loops.
package ir
