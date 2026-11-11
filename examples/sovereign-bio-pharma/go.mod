module rawgo.local/examples/sovereign-bio-pharma

go 1.27

require (
	rawgo.local/primitives/cas v0.1.0
	rawgo.local/primitives/fmindex v0.1.0
	rawgo.local/primitives/ode v0.1.0
	rawgo.local/primitives/ot v0.1.0
	rawgo.local/primitives/privacy v0.1.0
	rawgo.local/primitives/roaring v0.1.0
	rawgo.local/primitives/router v0.2.0
	rawgo.local/primitives/view v0.1.0
)

replace (
	rawgo.local/primitives/cas => ../../primitives/cas
	rawgo.local/primitives/fmindex => ../../primitives/fmindex
	rawgo.local/primitives/ode => ../../primitives/ode
	rawgo.local/primitives/ot => ../../primitives/ot
	rawgo.local/primitives/privacy => ../../primitives/privacy
	rawgo.local/primitives/roaring => ../../primitives/roaring
	rawgo.local/primitives/router => ../../primitives/router
	rawgo.local/primitives/view => ../../primitives/view
)
