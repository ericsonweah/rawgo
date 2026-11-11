module rawgo.local/examples/sovereign-smt-dpllt

go 1.27

require (
	rawgo.local/primitives/bdd v0.0.0
	rawgo.local/primitives/cdcl v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/pdr v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/smt v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/bdd => ../../primitives/bdd
	rawgo.local/primitives/cdcl => ../../primitives/cdcl
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/pdr => ../../primitives/pdr
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/smt => ../../primitives/smt
	rawgo.local/primitives/view => ../../primitives/view
)
