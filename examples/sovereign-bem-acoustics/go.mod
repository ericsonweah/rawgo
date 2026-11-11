module rawgo.local/examples/sovereign-bem-acoustics

go 1.27

require (
	rawgo.local/primitives/bem v0.0.0
	rawgo.local/primitives/fem v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/multigrid v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/spatial v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/bem => ../../primitives/bem
	rawgo.local/primitives/fem => ../../primitives/fem
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/multigrid => ../../primitives/multigrid
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/spatial => ../../primitives/spatial
	rawgo.local/primitives/view => ../../primitives/view
)
