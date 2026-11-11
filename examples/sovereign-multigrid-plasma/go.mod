module rawgo.local/examples/sovereign-multigrid-plasma

go 1.27

require (
	rawgo.local/primitives/fem v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/multigrid v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/tensor v0.0.0
	rawgo.local/primitives/view v0.0.0
	rawgo.local/primitives/waveeq v0.0.0
)

replace (
	rawgo.local/primitives/fem => ../../primitives/fem
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/multigrid => ../../primitives/multigrid
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tensor => ../../primitives/tensor
	rawgo.local/primitives/view => ../../primitives/view
	rawgo.local/primitives/waveeq => ../../primitives/waveeq
)
