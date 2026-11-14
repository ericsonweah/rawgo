module github.com/ericsonweah/rawgo/examples/sovereign-chordal-compiler

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/chordal v0.0.0
	github.com/ericsonweah/rawgo/primitives/pgm v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/solver v0.0.0
	github.com/ericsonweah/rawgo/primitives/treewidth v0.0.0
	github.com/ericsonweah/rawgo/primitives/tropical v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/chordal => ../../primitives/chordal
	github.com/ericsonweah/rawgo/primitives/pgm => ../../primitives/pgm
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/solver => ../../primitives/solver
	github.com/ericsonweah/rawgo/primitives/treewidth => ../../primitives/treewidth
	github.com/ericsonweah/rawgo/primitives/tropical => ../../primitives/tropical
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
