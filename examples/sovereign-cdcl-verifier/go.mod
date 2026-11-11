module rawgo.local/examples/sovereign-cdcl-verifier

go 1.27

require (
	rawgo.local/primitives/cdcl v0.0.0
	rawgo.local/primitives/grobner v0.0.0
	rawgo.local/primitives/hypergraph v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/policy v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/cdcl => ../../primitives/cdcl
	rawgo.local/primitives/grobner => ../../primitives/grobner
	rawgo.local/primitives/hypergraph => ../../primitives/hypergraph
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/policy => ../../primitives/policy
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
