module rawgo.local/examples/sovereign-systemic-contagion

go 1.27

require (
	rawgo.local/primitives/copula v0.0.0
	rawgo.local/primitives/evt v0.0.0
	rawgo.local/primitives/monitor v0.0.0
	rawgo.local/primitives/pgm v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/treewidth v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/copula => ../../primitives/copula
	rawgo.local/primitives/evt => ../../primitives/evt
	rawgo.local/primitives/monitor => ../../primitives/monitor
	rawgo.local/primitives/pgm => ../../primitives/pgm
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/treewidth => ../../primitives/treewidth
	rawgo.local/primitives/view => ../../primitives/view
)
