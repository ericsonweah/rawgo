module rawgo.local/examples/sovereign-rpca-pursuit

go 1.27.3

require (
	rawgo.local/primitives/admm v0.0.0
	rawgo.local/primitives/dmd v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/rpca v0.0.0
	rawgo.local/primitives/tensor v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/admm => ../../primitives/admm
	rawgo.local/primitives/dmd => ../../primitives/dmd
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/rpca => ../../primitives/rpca
	rawgo.local/primitives/tensor => ../../primitives/tensor
	rawgo.local/primitives/view => ../../primitives/view
)
