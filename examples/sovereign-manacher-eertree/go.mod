module github.com/ericsonweah/rawgo/examples/sovereign-manacher-eertree

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/automata v0.1.0
	github.com/ericsonweah/rawgo/primitives/bwt v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.10.0
	github.com/ericsonweah/rawgo/primitives/manacher v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.2.0
	github.com/ericsonweah/rawgo/primitives/sais v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/automata => ../../primitives/automata
	github.com/ericsonweah/rawgo/primitives/bwt => ../../primitives/bwt
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/manacher => ../../primitives/manacher
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sais => ../../primitives/sais
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
