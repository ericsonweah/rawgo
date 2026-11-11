module rawgo.local/examples/sovereign-fst-transducer

go 1.27

require (
	rawgo.local/primitives/automata v0.0.0
	rawgo.local/primitives/fst v0.0.0
	rawgo.local/primitives/live v0.0.0
	rawgo.local/primitives/router v0.0.0
	rawgo.local/primitives/sais v0.0.0
	rawgo.local/primitives/search v0.0.0
	rawgo.local/primitives/view v0.0.0
)

replace (
	rawgo.local/primitives/automata => ../../primitives/automata
	rawgo.local/primitives/fst => ../../primitives/fst
	rawgo.local/primitives/live => ../../primitives/live
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sais => ../../primitives/sais
	rawgo.local/primitives/search => ../../primitives/search
	rawgo.local/primitives/view => ../../primitives/view
)
