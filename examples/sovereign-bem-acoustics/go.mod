module github.com/ericsonweah/rawgo/examples/sovereign-bem-acoustics

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/bem v0.0.0
	github.com/ericsonweah/rawgo/primitives/fem v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/multigrid v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/spatial v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/bem => ../../primitives/bem
	github.com/ericsonweah/rawgo/primitives/fem => ../../primitives/fem
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/multigrid => ../../primitives/multigrid
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/spatial => ../../primitives/spatial
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
