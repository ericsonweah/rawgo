module github.com/ericsonweah/rawgo/examples/sovereign-fst-transducer

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/automata v0.0.0
	github.com/ericsonweah/rawgo/primitives/fst v0.0.0
	github.com/ericsonweah/rawgo/primitives/live v0.0.0
	github.com/ericsonweah/rawgo/primitives/router v0.0.0
	github.com/ericsonweah/rawgo/primitives/sais v0.0.0
	github.com/ericsonweah/rawgo/primitives/search v0.0.0
	github.com/ericsonweah/rawgo/primitives/view v0.0.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/automata => ../../primitives/automata
	github.com/ericsonweah/rawgo/primitives/fst => ../../primitives/fst
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sais => ../../primitives/sais
	github.com/ericsonweah/rawgo/primitives/search => ../../primitives/search
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
