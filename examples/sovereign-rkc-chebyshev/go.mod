module github.com/ericsonweah/rawgo/examples/sovereign-rkc-chebyshev

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/imex v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.11.0
	github.com/ericsonweah/rawgo/primitives/ode v0.1.0
	github.com/ericsonweah/rawgo/primitives/pade v0.1.0
	github.com/ericsonweah/rawgo/primitives/rkc v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/imex => ../../primitives/imex
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/ode => ../../primitives/ode
	github.com/ericsonweah/rawgo/primitives/pade => ../../primitives/pade
	github.com/ericsonweah/rawgo/primitives/rkc => ../../primitives/rkc
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
