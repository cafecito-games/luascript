package analysis_test

import (
	"fmt"

	"github.com/cafecito-games/luascript/pkg/analysis"
	"github.com/cafecito-games/luascript/pkg/luascript"
)

// A host that already describes its API for the LuaLS renderer converts the
// compatible part, adds what only a profile can state, and validates again.
func ExampleProfileFromHostSurface() {
	surface := luascript.HostSurface{
		Fields: []luascript.SurfaceField{{Name: "player", Type: "Player"}},
		Handles: []luascript.SurfaceHandle{
			{
				Name:   "Player",
				Fields: []luascript.SurfaceField{{Name: "bag", Type: "Bag"}},
			},
			{
				Name: "Bag",
				Methods: []luascript.SurfaceFunction{{
					Name:        "take",
					Description: "Remove items from the bag.",
					Params: []luascript.SurfaceParam{
						{Name: "item", Type: "string"},
						{Name: "count", Type: "integer", Optional: true},
					},
					Returns: []luascript.SurfaceReturn{{Type: "integer", Nullable: true}},
				}},
			},
		},
	}

	profile, err := analysis.ProfileFromHostSurface(surface)
	if err != nil {
		fmt.Println(err)
		return
	}

	bag := profile.Types["Bag"]
	take := bag.Methods["take"]
	take.Effects = []string{"mutates-player"}
	bag.Methods["take"] = take

	validated, err := analysis.ValidateProfile(profile)
	if err != nil {
		fmt.Println(err)
		return
	}
	reached, _ := validated.ResolveFieldPath("Player", "bag")
	method, _ := validated.Type(reached)
	fmt.Println(reached, analysis.FunctionType(analysis.Signature{
		Params:  method.Methods["take"].Params,
		Returns: method.Methods["take"].Returns,
	}))

	surface.Handles[1].Methods[0].Returns[0].Type = "list<integer>"
	_, err = analysis.ProfileFromHostSurface(surface)
	fmt.Println(err)

	// Output:
	// Bag function(item: string, count?: integer) -> (optional(integer))
	// host surface: $.handles[1].methods[0].returns[0].type: type "list<integer>": host surface lists are unsupported by conversion; declare the list in the profile
}
