module rawgo.local/examples/sovereign-quantum-hypergraph

go 1.27

require (
	rawgo.local/primitives/chordal v0.0.0
	rawgo.local/primitives/datalog v0.0.0
	rawgo.local/primitives/hypergraph v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/matching v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/tropical v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/chordal => ../../primitives/chordal
	rawgo.local/primitives/datalog => ../../primitives/datalog
	rawgo.local/primitives/hypergraph => ../../primitives/hypergraph
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/matching => ../../primitives/matching
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tropical => ../../primitives/tropical
	rawgo.local/primitives/view => ../../primitives/view
)
