module github.com/ericsonweah/rawgo/examples/sovereign-glushkov-regex

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/angluin v0.2.0
	github.com/ericsonweah/rawgo/primitives/automata v0.1.0
	github.com/ericsonweah/rawgo/primitives/glushkov v0.1.0
	github.com/ericsonweah/rawgo/primitives/hopcroft v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/angluin => ../../primitives/angluin
	github.com/ericsonweah/rawgo/primitives/automata => ../../primitives/automata
	github.com/ericsonweah/rawgo/primitives/glushkov => ../../primitives/glushkov
	github.com/ericsonweah/rawgo/primitives/hopcroft => ../../primitives/hopcroft
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
