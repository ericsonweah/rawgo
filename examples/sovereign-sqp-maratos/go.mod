module github.com/ericsonweah/rawgo/examples/sovereign-sqp-maratos

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/broyden v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.11.0
	github.com/ericsonweah/rawgo/primitives/opt v0.1.0
	github.com/ericsonweah/rawgo/primitives/pade v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.1.0
	github.com/ericsonweah/rawgo/primitives/sqp v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/broyden => ../../primitives/broyden
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/opt => ../../primitives/opt
	github.com/ericsonweah/rawgo/primitives/pade => ../../primitives/pade
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sqp => ../../primitives/sqp
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
