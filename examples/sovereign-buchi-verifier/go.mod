module github.com/ericsonweah/rawgo/examples/sovereign-buchi-verifier

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/buchi v0.0.0
	github.com/ericsonweah/rawgo/primitives/chowliu v0.0.0
	github.com/ericsonweah/rawgo/primitives/kripke v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/mcts v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/buchi => ../../primitives/buchi
	github.com/ericsonweah/rawgo/primitives/chowliu => ../../primitives/chowliu
	github.com/ericsonweah/rawgo/primitives/kripke => ../../primitives/kripke
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/mcts => ../../primitives/mcts
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
