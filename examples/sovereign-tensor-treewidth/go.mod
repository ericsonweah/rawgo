module rawgo.local/examples/sovereign-tensor-treewidth

go 1.27

require (
	rawgo.local/primitives/copula v0.0.0
	rawgo.local/primitives/matching v0.0.0
	rawgo.local/primitives/pgm v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/treewidth v0.0.0
	rawgo.local/primitives/tropical v0.0.0
	rawgo.local/primitives/tucker v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/copula => ../../primitives/copula
	rawgo.local/primitives/matching => ../../primitives/matching
	rawgo.local/primitives/pgm => ../../primitives/pgm
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/treewidth => ../../primitives/treewidth
	rawgo.local/primitives/tropical => ../../primitives/tropical
	rawgo.local/primitives/tucker => ../../primitives/tucker
	rawgo.local/primitives/view => ../../primitives/view
)
