module rawgo.local/examples/sovereign-lyndon-necklace

go 1.27.3

require (
	rawgo.local/primitives/automata v0.1.0
	rawgo.local/primitives/live v0.10.0
	rawgo.local/primitives/lyndon v0.1.0
	rawgo.local/primitives/manacher v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/sais v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/automata => ../../primitives/automata
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/lyndon => ../../primitives/lyndon
	rawgo.local/primitives/manacher => ../../primitives/manacher
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sais => ../../primitives/sais
	rawgo.local/primitives/view => ../../primitives/view
)
