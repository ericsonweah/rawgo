module rawgo.local/examples/sovereign-fista-proximal

go 1.27.3

require (
	rawgo.local/primitives/fista v0.1.0
	rawgo.local/primitives/frankwolfe v0.1.0
	rawgo.local/primitives/live v0.10.0
	rawgo.local/primitives/mehrotra v0.1.0
	rawgo.local/primitives/opt v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/fista => ../../primitives/fista
	rawgo.local/primitives/frankwolfe => ../../primitives/frankwolfe
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/mehrotra => ../../primitives/mehrotra
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
