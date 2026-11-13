module github.com/ericsonweah/rawgo/examples/sovereign-defense-c4isr

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/control v0.1.0
	github.com/ericsonweah/rawgo/primitives/dkg v0.1.0
	github.com/ericsonweah/rawgo/primitives/fountain v0.1.0
	github.com/ericsonweah/rawgo/primitives/gametheory v0.1.0
	github.com/ericsonweah/rawgo/primitives/mtl v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.2.0
	github.com/ericsonweah/rawgo/primitives/sessiontype v0.1.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/control => ../../primitives/control
	github.com/ericsonweah/rawgo/primitives/dkg => ../../primitives/dkg
	github.com/ericsonweah/rawgo/primitives/fountain => ../../primitives/fountain
	github.com/ericsonweah/rawgo/primitives/gametheory => ../../primitives/gametheory
	github.com/ericsonweah/rawgo/primitives/mtl => ../../primitives/mtl
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/sessiontype => ../../primitives/sessiontype
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
