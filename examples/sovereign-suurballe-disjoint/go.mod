module github.com/ericsonweah/rawgo/examples/sovereign-suurballe-disjoint

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/dinic v0.0.0
	github.com/ericsonweah/rawgo/primitives/graph v0.0.0
	github.com/ericsonweah/rawgo/primitives/johnson v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/suurballe v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/dinic => ../../primitives/dinic
	github.com/ericsonweah/rawgo/primitives/graph => ../../primitives/graph
	github.com/ericsonweah/rawgo/primitives/johnson => ../../primitives/johnson
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/suurballe => ../../primitives/suurballe
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
