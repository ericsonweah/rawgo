module github.com/ericsonweah/rawgo/examples/sovereign-weno-hyperbolic

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/chebyshev v0.0.0
	github.com/ericsonweah/rawgo/primitives/fvm v0.0.0
	github.com/ericsonweah/rawgo/primitives/lbm v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
	github.com/ericsonweah/rawgo/primitives/weno v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/chebyshev => ../../primitives/chebyshev
	github.com/ericsonweah/rawgo/primitives/fvm => ../../primitives/fvm
	github.com/ericsonweah/rawgo/primitives/lbm => ../../primitives/lbm
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/weno => ../../primitives/weno
)
