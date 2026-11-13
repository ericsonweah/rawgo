module github.com/ericsonweah/rawgo/examples/sovereign-knuthbendix-rewrite

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/cdcl v0.0.0
	github.com/ericsonweah/rawgo/primitives/egraph v0.0.0
	github.com/ericsonweah/rawgo/primitives/knuthbendix v0.0.0
	github.com/ericsonweah/rawgo/primitives/kripke v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/cdcl => ../../primitives/cdcl
	github.com/ericsonweah/rawgo/primitives/egraph => ../../primitives/egraph
	github.com/ericsonweah/rawgo/primitives/knuthbendix => ../../primitives/knuthbendix
	github.com/ericsonweah/rawgo/primitives/kripke => ../../primitives/kripke
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
