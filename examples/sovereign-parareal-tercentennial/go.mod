module github.com/ericsonweah/rawgo/examples/sovereign-parareal-tercentennial

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/chebyshev v0.1.0
	github.com/ericsonweah/rawgo/primitives/dg v0.2.0
	github.com/ericsonweah/rawgo/primitives/etdrk4 v0.2.0
	github.com/ericsonweah/rawgo/primitives/fem v0.3.0
	github.com/ericsonweah/rawgo/primitives/gaussquad v0.2.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/ode v0.1.0
	github.com/ericsonweah/rawgo/primitives/parareal v0.2.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/chebyshev => ../../primitives/chebyshev
	github.com/ericsonweah/rawgo/primitives/dg => ../../primitives/dg
	github.com/ericsonweah/rawgo/primitives/etdrk4 => ../../primitives/etdrk4
	github.com/ericsonweah/rawgo/primitives/fem => ../../primitives/fem
	github.com/ericsonweah/rawgo/primitives/gaussquad => ../../primitives/gaussquad
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/ode => ../../primitives/ode
	github.com/ericsonweah/rawgo/primitives/parareal => ../../primitives/parareal
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
