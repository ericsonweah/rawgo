module rawgo.local/examples/sovereign-broyden-anderson

go 1.27

require (
	rawgo.local/primitives/broyden v0.0.0
	rawgo.local/primitives/cmaes v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/opt v0.0.0
	rawgo.local/primitives/pade v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/broyden => ../../primitives/broyden
	rawgo.local/primitives/cmaes => ../../primitives/cmaes
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/pade => ../../primitives/pade
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
