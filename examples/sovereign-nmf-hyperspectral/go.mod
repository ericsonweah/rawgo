module rawgo.local/examples/sovereign-nmf-hyperspectral

go 1.27

require (
	rawgo.local/primitives/gp v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/nmf v0.0.0
	rawgo.local/primitives/nystrom v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/tensor v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/gp => ../../primitives/gp
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/nmf => ../../primitives/nmf
	rawgo.local/primitives/nystrom => ../../primitives/nystrom
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tensor => ../../primitives/tensor
	rawgo.local/primitives/view => ../../primitives/view
)
