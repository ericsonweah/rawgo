module rawgo.local/examples/sovereign-chordal-compiler

go 1.27

require (
	rawgo.local/primitives/chordal v0.0.0
	rawgo.local/primitives/pgm v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/solver v0.0.0
	rawgo.local/primitives/treewidth v0.0.0
	rawgo.local/primitives/tropical v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/chordal => ../../primitives/chordal
	rawgo.local/primitives/pgm => ../../primitives/pgm
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/solver => ../../primitives/solver
	rawgo.local/primitives/treewidth => ../../primitives/treewidth
	rawgo.local/primitives/tropical => ../../primitives/tropical
	rawgo.local/primitives/view => ../../primitives/view
)
