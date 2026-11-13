module github.com/ericsonweah/rawgo/examples/sovereign-gomory-cuts

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/dlx v0.1.0
	github.com/ericsonweah/rawgo/primitives/gomory v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.11.0
	github.com/ericsonweah/rawgo/primitives/router v0.1.0
	github.com/ericsonweah/rawgo/primitives/smt v0.1.0
	github.com/ericsonweah/rawgo/primitives/solver v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/dlx => ../../primitives/dlx
	github.com/ericsonweah/rawgo/primitives/gomory => ../../primitives/gomory
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/smt => ../../primitives/smt
	github.com/ericsonweah/rawgo/primitives/solver => ../../primitives/solver
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
