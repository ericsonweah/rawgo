module github.com/ericsonweah/rawgo/examples/sovereign-arnoldi-gmres

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/arnoldi v0.0.0
	github.com/ericsonweah/rawgo/primitives/chebyshev v0.0.0
	github.com/ericsonweah/rawgo/primitives/lanczos v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/solver v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/arnoldi => ../../primitives/arnoldi
	github.com/ericsonweah/rawgo/primitives/chebyshev => ../../primitives/chebyshev
	github.com/ericsonweah/rawgo/primitives/lanczos => ../../primitives/lanczos
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/solver => ../../primitives/solver
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
