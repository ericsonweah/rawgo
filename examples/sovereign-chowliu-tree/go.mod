module rawgo.local/examples/sovereign-chowliu-tree

go 1.27.3

require (
	rawgo.local/primitives/chowliu v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/nystrom v0.0.0
	rawgo.local/primitives/pgm v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/sinkhorn v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/chowliu => ../../primitives/chowliu
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/nystrom => ../../primitives/nystrom
	rawgo.local/primitives/pgm => ../../primitives/pgm
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sinkhorn => ../../primitives/sinkhorn
	rawgo.local/primitives/view => ../../primitives/view
)
