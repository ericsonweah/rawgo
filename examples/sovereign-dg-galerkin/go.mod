module github.com/ericsonweah/rawgo/examples/sovereign-dg-galerkin

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/dg v0.0.0
	github.com/ericsonweah/rawgo/primitives/fem v0.0.0
	github.com/ericsonweah/rawgo/primitives/imex v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
	github.com/ericsonweah/rawgo/primitives/weno v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/dg => ../../primitives/dg
	github.com/ericsonweah/rawgo/primitives/fem => ../../primitives/fem
	github.com/ericsonweah/rawgo/primitives/imex => ../../primitives/imex
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/weno => ../../primitives/weno
)
