module github.com/ericsonweah/rawgo/examples/sovereign-bio-pharma

go 1.27

require (
	github.com/ericsonweah/rawgo/primitives/cas v0.1.0
	github.com/ericsonweah/rawgo/primitives/fmindex v0.1.0
	github.com/ericsonweah/rawgo/primitives/ode v0.1.0
	github.com/ericsonweah/rawgo/primitives/ot v0.1.0
	github.com/ericsonweah/rawgo/primitives/privacy v0.1.0
	github.com/ericsonweah/rawgo/primitives/roaring v0.1.0
	github.com/ericsonweah/rawgo/primitives/router v0.2.0
	github.com/ericsonweah/rawgo/primitives/view v0.1.0
)

replace (
	github.com/ericsonweah/rawgo/primitives/cas => ../../primitives/cas
	github.com/ericsonweah/rawgo/primitives/fmindex => ../../primitives/fmindex
	github.com/ericsonweah/rawgo/primitives/ode => ../../primitives/ode
	github.com/ericsonweah/rawgo/primitives/ot => ../../primitives/ot
	github.com/ericsonweah/rawgo/primitives/privacy => ../../primitives/privacy
	github.com/ericsonweah/rawgo/primitives/roaring => ../../primitives/roaring
	github.com/ericsonweah/rawgo/primitives/router => ../../primitives/router
	github.com/ericsonweah/rawgo/primitives/view => ../../primitives/view
)
