module github.com/ericsonweah/rawgo/examples/sovereign-broyden-anderson

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/broyden v0.1.0
	github.com/ericsonweah/rawgo/primitives/cmaes v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/opt v0.1.0
	github.com/ericsonweah/rawgo/primitives/pade v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/broyden => ../../primitives/broyden
	github.com/ericsonweah/rawgo/primitives/cmaes => ../../primitives/cmaes
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/opt => ../../primitives/opt
	github.com/ericsonweah/rawgo/primitives/pade => ../../primitives/pade
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
