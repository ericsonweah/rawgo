module github.com/ericsonweah/rawgo/examples/sovereign-quantum-hypergraph

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/chordal v0.1.0
	github.com/ericsonweah/rawgo/primitives/datalog v0.2.1
	github.com/ericsonweah/rawgo/primitives/hypergraph v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/matching v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/tropical v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/chordal => ../../primitives/chordal
	github.com/ericsonweah/rawgo/primitives/datalog => ../../primitives/datalog
	github.com/ericsonweah/rawgo/primitives/hypergraph => ../../primitives/hypergraph
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/matching => ../../primitives/matching
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/tropical => ../../primitives/tropical
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
