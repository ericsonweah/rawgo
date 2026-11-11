module rawgo.local/examples/sovereign-defense-c4isr

go 1.27

require (
	rawgo.local/primitives/control v0.1.0
	rawgo.local/primitives/dkg v0.1.0
	rawgo.local/primitives/fountain v0.1.0
	rawgo.local/primitives/gametheory v0.1.0
	rawgo.local/primitives/mtl v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/sessiontype v0.1.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/control => ../../primitives/control
	rawgo.local/primitives/dkg => ../../primitives/dkg
	rawgo.local/primitives/fountain => ../../primitives/fountain
	rawgo.local/primitives/gametheory => ../../primitives/gametheory
	rawgo.local/primitives/mtl => ../../primitives/mtl
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/sessiontype => ../../primitives/sessiontype
	rawgo.local/primitives/view => ../../primitives/view
)
