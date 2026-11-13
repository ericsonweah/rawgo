module github.com/ericsonweah/rawgo/examples/sovereign-networksimplex-circulation

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/dinic v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.10.0
	github.com/ericsonweah/rawgo/primitives/mincostflow v0.1.0
	github.com/ericsonweah/rawgo/primitives/networksimplex v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
	github.com/ericsonweah/rawgo/primitives/yen v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/dinic => ../../primitives/dinic
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/mincostflow => ../../primitives/mincostflow
	github.com/ericsonweah/rawgo/primitives/networksimplex => ../../primitives/networksimplex
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
	github.com/ericsonweah/rawgo/primitives/yen => ../../primitives/yen
)
