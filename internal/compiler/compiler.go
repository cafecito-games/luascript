package compiler

import (
	"errors"
	"fmt"

	"github.com/cafecito-games/luascript/internal/astcomp"
	"github.com/cafecito-games/luascript/internal/code"
	"github.com/cafecito-games/luascript/internal/ir"
	"github.com/cafecito-games/luascript/internal/ircomp"
	"github.com/cafecito-games/luascript/internal/parsing"
	"github.com/cafecito-games/luascript/internal/scanner"
)

// Error reports a syntax or compilation failure with source location metadata.
type Error struct {
	ChunkName string
	Line      int
	Column    int
	Message   string
}

func (compileErr *Error) Error() string {
	if compileErr.Line > 0 {
		if compileErr.Column > 0 {
			return fmt.Sprintf("%s:%d:%d: %s", compileErr.ChunkName, compileErr.Line, compileErr.Column, compileErr.Message)
		}
		return fmt.Sprintf("%s:%d: %s", compileErr.ChunkName, compileErr.Line, compileErr.Message)
	}
	return fmt.Sprintf("%s: %s", compileErr.ChunkName, compileErr.Message)
}

// Unit represents an immutable compiled Lua chunk ready to be loaded into a VM.
type Unit struct {
	Name       string
	SourceSize int
	Code       *code.Unit
}

// Options configures Lua source compilation.
type Options struct {
	ReservedGlobal bool
}

// Compile compiles Lua 5.5 source bytes into an immutable bytecode Unit.
func Compile(name string, source []byte, options Options) (compiled *Unit, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = &Error{
				ChunkName: name,
				Message:   fmt.Sprintf("internal compiler error: %v", recovered),
			}
		}
	}()

	var scannerOptions []scanner.Option
	if options.ReservedGlobal {
		scannerOptions = append(scannerOptions, scanner.WithReservedGlobal())
	}

	lexer := scanner.New(name, source, scannerOptions...)
	block, err := parsing.ParseChunk(lexer)
	if err != nil {
		return nil, wrapParseError(name, err)
	}

	constantIndex, constants, err := astcomp.CompileLuaChunk(name, block)
	if err != nil {
		return nil, wrapCompileError(name, err)
	}

	codeUnit, err := compileIR(name, constantIndex, ir.Optimise(constants, ir.PropagateCopies, ir.HoistConstants, ir.LowerCells))
	if errors.Is(err, ircomp.ErrNotEnoughRegisters) {
		codeUnit, err = compileIR(name, constantIndex, ir.Optimise(constants, ir.PropagateCopies, ir.LowerCells))
	}
	if err != nil {
		return nil, wrapCompileError(name, err)
	}

	return &Unit{
		Name:       name,
		SourceSize: len(source),
		Code:       codeUnit,
	}, nil
}

func compileIR(name string, constantIndex uint, constants []ir.Constant) (*code.Unit, error) {
	constantCompiler := ircomp.NewConstantCompiler(constants, code.NewBuilder(name))
	constantCompiler.QueueConstant(constantIndex)
	return constantCompiler.CompileQueue()
}

func wrapParseError(name string, err error) error {
	var parseErr parsing.Error
	if errors.As(err, &parseErr) {
		line := 0
		column := 0
		if parseErr.Got != nil {
			line = parseErr.Got.Line
			column = parseErr.Got.Column
		}
		return &Error{
			ChunkName: name,
			Line:      line,
			Column:    column,
			Message:   parseErr.Description(),
		}
	}
	return &Error{
		ChunkName: name,
		Message:   err.Error(),
	}
}

func wrapCompileError(name string, err error) error {
	var astErr astcomp.Error
	if errors.As(err, &astErr) {
		line := 0
		column := 0
		if astErr.Where != nil {
			pos := astErr.Where.Locate().StartPos()
			line = pos.Line
			column = pos.Column
		}
		return &Error{
			ChunkName: name,
			Line:      line,
			Column:    column,
			Message:   astErr.Message,
		}
	}
	var compilePanic *ircomp.CompilationPanic
	if errors.As(err, &compilePanic) {
		return &Error{
			ChunkName: name,
			Line:      int(compilePanic.Line()),
			Message:   compilePanic.Message(),
		}
	}
	return &Error{
		ChunkName: name,
		Message:   err.Error(),
	}
}
