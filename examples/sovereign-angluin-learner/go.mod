module rawgo.local/examples/sovereign-angluin-learner

go 1.27.3

require (
	rawgo.local/primitives/angluin v0.0.0
	rawgo.local/primitives/automata v0.0.0
	rawgo.local/primitives/hopcroft v0.0.0
	rawgo.local/primitives/kripke v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/angluin => ../../primitives/angluin
	rawgo.local/primitives/automata => ../../primitives/automata
	rawgo.local/primitives/hopcroft => ../../primitives/hopcroft
	rawgo.local/primitives/kripke => ../../primitives/kripke
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
