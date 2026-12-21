package analysis_test

import (
	"fmt"

	"github.com/cafecito-games/luascript/pkg/analysis"
)

// Declare the function the host calls and supply its argument fields per document.
func ExampleChunk() {
	profile := analysis.DefaultProfile()
	profile.Types = map[string]analysis.TypeDefinition{
		"Context": {Fields: map[string]analysis.Field{"tick": {Type: analysis.NamedType("integer")}}},
		"Args":    {},
	}
	profile.Chunk = &analysis.Chunk{
		Returns: analysis.ChunkReturnsFunction,
		Entry: &analysis.Entry{
			Params: []analysis.Parameter{
				{Name: "ctx", Type: analysis.NamedType("Context")},
				{Name: "args", Type: analysis.NamedType("Args")},
			},
			Returns: []analysis.Type{analysis.NamedType("string")},
		},
	}
	validated, err := analysis.ValidateProfile(profile)
	if err != nil {
		panic(err)
	}
	document := analysis.EmptyDocumentContext()
	document.Fields = map[string]map[string]analysis.ContextField{
		"Args": {"threshold": {Type: analysis.NamedType("integer")}},
	}
	context, err := validated.ValidateContext(document)
	if err != nil {
		panic(err)
	}
	source := []byte(`return function(world, params)
		if world.tick >= params.threshold then return "success" end
		return "running"
	end`)
	result, err := analysis.Diagnose(source, context, analysis.DiagnoseOptions{})
	if err != nil {
		panic(err)
	}
	fmt.Println(len(result.Diagnostics))
	// Output: 0
}
