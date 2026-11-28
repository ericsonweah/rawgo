module github.com/ericsonweah/rawgo/examples/sovereign-bronkerbosch-clique

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/bronkerbosch v0.1.0
	github.com/ericsonweah/rawgo/primitives/dlx v0.1.0
	github.com/ericsonweah/rawgo/primitives/graph v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/planarity v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/vf2 v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/bronkerbosch => ../../primitives/bronkerbosch
	github.com/ericsonweah/rawgo/primitives/dlx => ../../primitives/dlx
	github.com/ericsonweah/rawgo/primitives/graph => ../../primitives/graph
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/planarity => ../../primitives/planarity
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/vf2 => ../../primitives/vf2
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
