module rawgo.local/examples/sovereign-mehrotra-ipm

go 1.27.3

require (
	rawgo.local/primitives/frankwolfe v0.0.0
	rawgo.local/primitives/lbfgs v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/mehrotra v0.0.0
	rawgo.local/primitives/opt v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/frankwolfe => ../../primitives/frankwolfe
	rawgo.local/primitives/lbfgs => ../../primitives/lbfgs
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/mehrotra => ../../primitives/mehrotra
	rawgo.local/primitives/opt => ../../primitives/opt
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
