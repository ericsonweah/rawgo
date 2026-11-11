module rawgo.local/examples/sovereign-trustregion-steihaug

go 1.27.3

require (
	rawgo.local/primitives/cmaes v0.1.0
	rawgo.local/primitives/fista v0.1.0
	rawgo.local/primitives/live v0.10.0
	rawgo.local/primitives/opt v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/trustregion v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/cmaes => ../../primitives/cmaes
	rawgo.local/primitives/fista => ../../primitives/fista
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/trustregion => ../../primitives/trustregion
	rawgo.local/primitives/view => ../../primitives/view
)
