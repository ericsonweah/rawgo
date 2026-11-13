module github.com/ericsonweah/rawgo/examples/sovereign-rosenbrock-stiff

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/live v0.10.0
	github.com/ericsonweah/rawgo/primitives/ode v0.1.0
	github.com/ericsonweah/rawgo/primitives/pade v0.1.0
	github.com/ericsonweah/rawgo/primitives/radau v0.1.0
	github.com/ericsonweah/rawgo/primitives/rosenbrock v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/ode => ../../primitives/ode
	github.com/ericsonweah/rawgo/primitives/pade => ../../primitives/pade
	github.com/ericsonweah/rawgo/primitives/radau => ../../primitives/radau
	github.com/ericsonweah/rawgo/primitives/rosenbrock => ../../primitives/rosenbrock
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
