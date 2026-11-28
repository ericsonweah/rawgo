module github.com/ericsonweah/rawgo/examples/sovereign-frankwolfe-sparse

go 1.27.3

require (
	github.com/ericsonweah/rawgo/primitives/admm v0.2.0
	github.com/ericsonweah/rawgo/primitives/frankwolfe v0.1.0
	github.com/ericsonweah/rawgo/primitives/live v0.2.1
	github.com/ericsonweah/rawgo/primitives/opt v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.3.0
	github.com/ericsonweah/rawgo/primitives/rpca v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.2.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/admm => ../../primitives/admm
	github.com/ericsonweah/rawgo/primitives/frankwolfe => ../../primitives/frankwolfe
	github.com/ericsonweah/rawgo/primitives/live => ../../primitives/live
	github.com/ericsonweah/rawgo/primitives/opt => ../../primitives/opt
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/rpca => ../../primitives/rpca
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
