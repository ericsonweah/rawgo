module rawgo.local/examples/sovereign-mcts-uct

go 1.27.3

require (
	rawgo.local/primitives/cdcl v0.0.0
	rawgo.local/primitives/gametheory v0.0.0
	rawgo.local/primitives/kripke v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/mcts v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/cdcl => ../../primitives/cdcl
	rawgo.local/primitives/gametheory => ../../primitives/gametheory
	rawgo.local/primitives/kripke => ../../primitives/kripke
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/mcts => ../../primitives/mcts
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
