module rawgo.local/examples/sovereign-hypergraph-diagnosis

go 1.27

require (
	rawgo.local/primitives/datalog v0.0.0
	rawgo.local/primitives/hypergraph v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/provenance v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/tutte v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/datalog => ../../primitives/datalog
	rawgo.local/primitives/hypergraph => ../../primitives/hypergraph
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/provenance => ../../primitives/provenance
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tutte => ../../primitives/tutte
	rawgo.local/primitives/view => ../../primitives/view
)
