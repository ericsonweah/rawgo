module rawgo.local/examples/sovereign-pdr-ic3

go 1.27.3

require (
	rawgo.local/primitives/bdd v0.1.0
	rawgo.local/primitives/buchi v0.1.0
	rawgo.local/primitives/cdcl v0.1.0
	rawgo.local/primitives/live v0.10.0
	rawgo.local/primitives/pdr v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/bdd => ../../primitives/bdd
	rawgo.local/primitives/buchi => ../../primitives/buchi
	rawgo.local/primitives/cdcl => ../../primitives/cdcl
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/pdr => ../../primitives/pdr
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
