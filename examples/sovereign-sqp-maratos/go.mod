module rawgo.local/examples/sovereign-sqp-maratos

go 1.27.3

require (
	rawgo.local/primitives/broyden v0.1.0
	rawgo.local/primitives/live v0.11.0
	rawgo.local/primitives/opt v0.1.0
	rawgo.local/primitives/pade v0.1.0
	rawgo.local/primitives/router v0.1.0
	rawgo.local/primitives/sqp v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/broyden => ../../primitives/broyden
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/pade => ../../primitives/pade
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sqp => ../../primitives/sqp
	rawgo.local/primitives/view => ../../primitives/view
)
