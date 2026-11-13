module github.com/ericsonweah/rawgo/examples/sovereign-hopcroftkarp-dm

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/dinic v0.1.0
	github.com/ericsonweah/rawgo/primitives/hopcroftkarp v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.10.0
	github.com/ericsonweah/rawgo/primitives/matching v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.2.0
	github.com/ericsonweah/rawgo/primitives/tarjan v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/dinic => ../../primitives/dinic
	github.com/ericsonweah/rawgo/primitives/hopcroftkarp => ../../primitives/hopcroftkarp
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/matching => ../../primitives/matching
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/tarjan => ../../primitives/tarjan
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
