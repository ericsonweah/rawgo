module github.com/ericsonweah/rawgo/examples/sovereign-tensor-treewidth

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/copula v0.2.0
	github.com/ericsonweah/rawgo/primitives/matching v0.1.0
	github.com/ericsonweah/rawgo/primitives/pgm v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/treewidth v0.1.0
	github.com/ericsonweah/rawgo/primitives/tropical v0.1.0
	github.com/ericsonweah/rawgo/primitives/tucker v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/copula => ../../primitives/copula
	github.com/ericsonweah/rawgo/primitives/matching => ../../primitives/matching
	github.com/ericsonweah/rawgo/primitives/pgm => ../../primitives/pgm
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/treewidth => ../../primitives/treewidth
	github.com/ericsonweah/rawgo/primitives/tropical => ../../primitives/tropical
	github.com/ericsonweah/rawgo/primitives/tucker => ../../primitives/tucker
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
