module github.com/ericsonweah/rawgo/examples/sovereign-fista-proximal

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/fista v0.1.0
	github.com/ericsonweah/rawgo/primitives/frankwolfe v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.10.0
	github.com/ericsonweah/rawgo/primitives/mehrotra v0.1.0
	github.com/ericsonweah/rawgo/primitives/opt v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/fista => ../../primitives/fista
	github.com/ericsonweah/rawgo/primitives/frankwolfe => ../../primitives/frankwolfe
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/mehrotra => ../../primitives/mehrotra
	github.com/ericsonweah/rawgo/primitives/opt => ../../primitives/opt
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
