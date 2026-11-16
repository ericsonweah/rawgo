module github.com/ericsonweah/rawgo/examples/sovereign-nmf-hyperspectral

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/gp v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/nmf v0.1.0
	github.com/ericsonweah/rawgo/primitives/nystrom v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/tensor v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/gp => ../../primitives/gp
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/nmf => ../../primitives/nmf
	github.com/ericsonweah/rawgo/primitives/nystrom => ../../primitives/nystrom
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/tensor => ../../primitives/tensor
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
