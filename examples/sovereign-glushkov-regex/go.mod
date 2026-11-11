module rawgo.local/examples/sovereign-glushkov-regex

go 1.27.3

require (
	rawgo.local/primitives/angluin v0.0.0
	rawgo.local/primitives/automata v0.0.0
	rawgo.local/primitives/glushkov v0.0.0
	rawgo.local/primitives/hopcroft v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/angluin => ../../primitives/angluin
	rawgo.local/primitives/automata => ../../primitives/automata
	rawgo.local/primitives/glushkov => ../../primitives/glushkov
	rawgo.local/primitives/hopcroft => ../../primitives/hopcroft
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
