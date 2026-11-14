module github.com/ericsonweah/rawgo/examples/sovereign-cdcl-verifier

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/cdcl v0.0.0
	github.com/ericsonweah/rawgo/primitives/grobner v0.0.0
	github.com/ericsonweah/rawgo/primitives/hypergraph v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.0
	github.com/ericsonweah/rawgo/primitives/policy v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/cdcl => ../../primitives/cdcl
	github.com/ericsonweah/rawgo/primitives/grobner => ../../primitives/grobner
	github.com/ericsonweah/rawgo/primitives/hypergraph => ../../primitives/hypergraph
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/policy => ../../primitives/policy
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
