module github.com/ericsonweah/rawgo/examples/sovereign-riccati-lqr

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/control v0.0.0
	github.com/ericsonweah/rawgo/primitives/kalmansmooth v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/riccati v0.0.0
	github.com/ericsonweah/rawgo/primitives/rk45 v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/control => ../../primitives/control
	github.com/ericsonweah/rawgo/primitives/kalmansmooth => ../../primitives/kalmansmooth
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/riccati => ../../primitives/riccati
	github.com/ericsonweah/rawgo/primitives/rk45 => ../../primitives/rk45
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
