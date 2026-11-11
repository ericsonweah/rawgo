module rawgo.local/examples/sovereign-buchi-verifier

go 1.27.3

require (
	rawgo.local/primitives/buchi v0.0.0
	rawgo.local/primitives/chowliu v0.0.0
	rawgo.local/primitives/kripke v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/mcts v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/buchi => ../../primitives/buchi
	rawgo.local/primitives/chowliu => ../../primitives/chowliu
	rawgo.local/primitives/kripke => ../../primitives/kripke
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/mcts => ../../primitives/mcts
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
