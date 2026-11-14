module github.com/ericsonweah/rawgo/examples/sovereign-rpca-pursuit

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/admm v0.0.0
	github.com/ericsonweah/rawgo/primitives/dmd v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/rpca v0.0.0
	github.com/ericsonweah/rawgo/primitives/tensor v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/admm => ../../primitives/admm
	github.com/ericsonweah/rawgo/primitives/dmd => ../../primitives/dmd
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/rpca => ../../primitives/rpca
	github.com/ericsonweah/rawgo/primitives/tensor => ../../primitives/tensor
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
