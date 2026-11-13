module github.com/ericsonweah/rawgo/examples/sovereign-chowliu-tree

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/chowliu v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/nystrom v0.0.0
	github.com/ericsonweah/rawgo/primitives/pgm v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/sinkhorn v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/chowliu => ../../primitives/chowliu
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/nystrom => ../../primitives/nystrom
	github.com/ericsonweah/rawgo/primitives/pgm => ../../primitives/pgm
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sinkhorn => ../../primitives/sinkhorn
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
