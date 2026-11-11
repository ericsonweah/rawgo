module rawgo.local/examples/sovereign-frankwolfe-sparse

go 1.27.3

require (
	rawgo.local/primitives/admm v0.0.0
	rawgo.local/primitives/frankwolfe v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/opt v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/rpca v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/admm => ../../primitives/admm
	rawgo.local/primitives/frankwolfe => ../../primitives/frankwolfe
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/rpca => ../../primitives/rpca
	rawgo.local/primitives/view => ../../primitives/view
)
