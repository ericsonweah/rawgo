module github.com/ericsonweah/rawgo/examples/sovereign-karger-mincut

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/graph v0.0.0
	github.com/ericsonweah/rawgo/primitives/karger v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/pushrelabel v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/stoerwagner v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/graph => ../../primitives/graph
	github.com/ericsonweah/rawgo/primitives/karger => ../../primitives/karger
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/pushrelabel => ../../primitives/pushrelabel
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/stoerwagner => ../../primitives/stoerwagner
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
