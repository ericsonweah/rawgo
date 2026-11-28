module github.com/ericsonweah/rawgo/examples/sovereign-tarjan-connectivity

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/cdcl v0.2.0
	github.com/ericsonweah/rawgo/primitives/dominator v0.1.0
	github.com/ericsonweah/rawgo/primitives/graph v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/tarjan v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/cdcl => ../../primitives/cdcl
	github.com/ericsonweah/rawgo/primitives/dominator => ../../primitives/dominator
	github.com/ericsonweah/rawgo/primitives/graph => ../../primitives/graph
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/tarjan => ../../primitives/tarjan
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
