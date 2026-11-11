module rawgo.local/examples/sovereign-buchi-ltl

go 1.27.3

require (
	rawgo.local/primitives/buchi v0.0.0
	rawgo.local/primitives/cdcl v0.0.0
	rawgo.local/primitives/kripke v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/tarjan v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/buchi => ../../primitives/buchi
	rawgo.local/primitives/cdcl => ../../primitives/cdcl
	rawgo.local/primitives/kripke => ../../primitives/kripke
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/tarjan => ../../primitives/tarjan
	rawgo.local/primitives/view => ../../primitives/view
)
